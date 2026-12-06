package main

import (
	"context"
	"fmt"
	"log/syslog"
	"net"
	"net/http"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	promcollectors "github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/sirupsen/logrus"
	lsyslog "github.com/sirupsen/logrus/hooks/syslog"
)

type ExporterConfig struct {
	Port int
	VRF  string
}

func buildInfoMetric(bi BuildInfo) prometheus.Collector {
	metric := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "sonic_exporter_build_info",
		Help: "Build information for the SONiC Prometheus exporter.",
	}, []string{
		"exporter_version", "exporter_revision", "go_version",
		"lib_prometheus_version", "lib_node_version",
	})
	metric.With(prometheus.Labels{
		"exporter_version":       bi.version,
		"exporter_revision":      bi.gitHash,
		"go_version":             bi.goVersion,
		"lib_prometheus_version": bi.promLibVersion,
		"lib_node_version":       bi.nodeLibVersion,
	}).Set(1)
	return metric
}

func attachToVRF(vrf string) func(string, string, syscall.RawConn) error {
	return func(network string, address string, c syscall.RawConn) error {
		if vrf == "" {
			return nil
		}
		var operr error
		fn := func(fd uintptr) {
			operr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, vrf)
		}
		if err := c.Control(fn); err != nil {
			return err
		}
		return operr
	}
}

func metricsHandler(w http.ResponseWriter, r *http.Request, log *logrus.Logger, registry *prometheus.Registry) {
	start := time.Now()

	h := promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
	h.ServeHTTP(w, r)

	duration := time.Since(start).Seconds()
	log.Infof("Metrics reporting done, took %.3f seconds", duration)
}

func loadAndWatchConfig(log *logrus.Logger, redisCfg redisClientConfig) (*ExporterConfig, error) {
	ctx := context.Background()

	configdb, err := newRedisClient(redisCfg, log)
	if err != nil {
		return nil, fmt.Errorf("connect to CONFIG_DB: %w", err)
	}

	cfg, err := configdb.HGetAll(ctx, "SONIC_EXPORTER|default").Result()
	if err != nil {
		_ = configdb.Close()
		return nil, fmt.Errorf("read configuration from Redis: %w", err)
	}

	cfgpat := fmt.Sprintf("__keyspace@%d__:%s", redisDBConfig, "SONIC_EXPORTER|default")
	cfgch := configdb.PSubscribe(ctx, cfgpat).Channel()
	go func() {
		for range cfgch {
			log.Info("Configuration change detected, restarting exporter")
			os.Exit(0)
		}
	}()

	port := int64(9893) // Registered Prometheus exporter port
	if value, found := cfg["port"]; found {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil || parsed < 1 || parsed > 65535 {
			_ = configdb.Close()
			return nil, fmt.Errorf("invalid port number %q", value)
		}
		port = parsed
	}

	return &ExporterConfig{
		Port: int(port),
		VRF:  cfg["vrf"],
	}, nil
}

func main() {
	bi := getBuildInfo()
	log := logrus.New()
	log.SetFormatter(&logrus.TextFormatter{
		DisableColors:    true,
		DisableTimestamp: true,
	})

	// SONiC rsyslog format is {container_name}#{binary}
	tag := "sonic_exporter#/sonic_exporter"
	hook, err := lsyslog.NewSyslogHook("udp", "127.0.0.1:514", syslog.LOG_INFO, tag)
	if err != nil {
		log.WithError(err).Warn("Unable to connect to the SONiC rsyslog receiver")
	} else {
		log.Hooks.Add(hook)
	}

	log.WithFields(logrus.Fields{
		"exporter-version":       bi.version,
		"exporter-git-hash":      bi.gitHash,
		"lib-prometheus-version": bi.promLibVersion,
		"lib-node-version":       bi.nodeLibVersion,
	}).Info("Starting up")

	config, err := loadAndWatchConfig(log, defaultRedisClientConfig(redisDBConfig))
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}
	log.WithFields(logrus.Fields{
		"port": config.Port,
		"vrf":  config.VRF,
	}).Info("Configuration loaded")

	listen := fmt.Sprintf(":%d", config.Port)
	lc := net.ListenConfig{Control: attachToVRF(config.VRF)}
	ln, err := lc.Listen(context.Background(), "tcp", listen)
	if err != nil {
		log.Fatalf("Failed to listen: %v", err)
	}
	defer ln.Close()

	if err := InitNodeFlags(); err != nil {
		log.Fatalf("Failed to initialize node collector flags: %v", err)
	}

	countersClient, err := newRedisClient(defaultRedisClientConfig(redisDBCounters), log)
	if err != nil {
		log.Fatalf("Failed to connect to COUNTERS_DB: %v", err)
	}
	stateClient, err := newRedisClient(defaultRedisClientConfig(redisDBState), log)
	if err != nil {
		log.Fatalf("Failed to connect to STATE_DB: %v", err)
	}

	registry := prometheus.NewRegistry()
	registry.MustRegister(promcollectors.NewProcessCollector(promcollectors.ProcessCollectorOpts{}))
	registry.MustRegister(promcollectors.NewGoCollector())
	registry.MustRegister(buildInfoMetric(bi))
	nc, err := NewNodeCollector(log)
	if err != nil {
		log.Fatalf("Failed to create node collector: %v", err)
	}
	registry.MustRegister(nc)
	registry.MustRegister(NewSonicCollector(log, countersClient, stateClient))

	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		metricsHandler(w, r, log, registry)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>
		<head><title>SONiC Exporter</title></head>
		<body>
		<h1>SONiC Exporter</h1>
		<p><a href="/metrics">Metrics</a></p>
		</body>
		</html>`))
	})

	go func() {
		if err := http.Serve(ln, mux); err != nil {
			log.Fatalf("Unable to serve: %v", err)
		}
	}()

	log.Infof("SONiC Prometheus exporter running on port %d (VRF %q)", config.Port, config.VRF)
	select {}
}

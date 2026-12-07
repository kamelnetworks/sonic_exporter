package main

import (
	"context"
	"errors"
	"fmt"
	"log/syslog"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	promcollectors "github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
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

func readExporterConfig(ctx context.Context, configdb redis.Cmdable) (*ExporterConfig, error) {
	cfg, err := configdb.HGetAll(ctx, "SONIC_EXPORTER|default").Result()
	if err != nil {
		return nil, fmt.Errorf("read configuration from Redis: %w", err)
	}

	port := int64(9893) // Registered Prometheus exporter port
	if value, found := cfg["port"]; found {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil || parsed < 1 || parsed > 65535 {
			return nil, fmt.Errorf("invalid port number %q", value)
		}
		port = parsed
	}

	return &ExporterConfig{
		Port: int(port),
		VRF:  cfg["vrf"],
	}, nil
}

// loadAndWatchConfig publishes the initial exporter configuration and every
// subsequent SONIC_EXPORTER|default change on updates. The caller keeps the
// process and listener alive; a configuration change must not exit the unit
// because the 202611 sonic-package-manager systemd template does not set
// Restart=.
func loadAndWatchConfig(ctx context.Context, log *logrus.Logger, redisCfg redisClientConfig, updates chan<- ExporterConfig) error {
	configdb, err := newRedisClient(redisCfg, log)
	if err != nil {
		return fmt.Errorf("connect to CONFIG_DB: %w", err)
	}
	defer configdb.Close()

	cfgpat := fmt.Sprintf("__keyspace@%d__:%s", redisDBConfig, "SONIC_EXPORTER|default")
	cfgch := configdb.PSubscribe(ctx, cfgpat).Channel()

	config, err := readExporterConfig(ctx, configdb)
	if err != nil {
		return err
	}
	updates <- *config

	for range cfgch {
		log.Info("Configuration change detected, reloading exporter listener")
		config, err := readExporterConfig(ctx, configdb)
		if err != nil {
			log.WithError(err).Error("Failed to reload configuration")
			continue
		}
		updates <- *config
	}
	return nil
}

func listenForConfig(config ExporterConfig) (net.Listener, error) {
	lc := net.ListenConfig{Control: attachToVRF(config.VRF)}
	return lc.Listen(context.Background(), "tcp", fmt.Sprintf(":%d", config.Port))
}

func startHTTPServer(ln net.Listener, mux *http.ServeMux, log *logrus.Logger) *http.Server {
	server := &http.Server{Handler: mux}
	go func() {
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.WithError(err).Error("HTTP server stopped")
		}
	}()
	return server
}

func newHTTPMux(log *logrus.Logger, registry *prometheus.Registry) *http.ServeMux {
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
	return mux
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

	ctx := context.Background()
	configUpdates := make(chan ExporterConfig, 4)
	configErr := make(chan error, 1)
	go func() {
		configErr <- loadAndWatchConfig(ctx, log, defaultRedisClientConfig(redisDBConfig), configUpdates)
	}()

	var config ExporterConfig
	select {
	case config = <-configUpdates:
	case err := <-configErr:
		log.Fatalf("Failed to load configuration: %v", err)
	}
	log.WithFields(logrus.Fields{
		"port": config.Port,
		"vrf":  config.VRF,
	}).Info("Configuration loaded")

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
	mux := newHTTPMux(log, registry)

	ln, err := listenForConfig(config)
	if err != nil {
		log.Fatalf("Failed to listen: %v", err)
	}
	server := startHTTPServer(ln, mux, log)
	log.Infof("SONiC Prometheus exporter running on port %d (VRF %q)", config.Port, config.VRF)

	for {
		select {
		case newConfig := <-configUpdates:
			if newConfig == config {
				continue
			}
			log.WithFields(logrus.Fields{
				"old-port": config.Port,
				"old-vrf":  config.VRF,
				"new-port": newConfig.Port,
				"new-vrf":  newConfig.VRF,
			}).Info("Applying new exporter configuration")

			_ = server.Close()

			newLn, err := listenForConfig(newConfig)
			if err != nil {
				log.WithError(err).Error("Failed to listen with the new configuration, restoring previous listener")
				newLn, err = listenForConfig(config)
				if err != nil {
					log.Fatalf("Failed to restore previous listener: %v", err)
				}
			} else {
				config = newConfig
			}

			server = startHTTPServer(newLn, mux, log)
			log.Infof("SONiC Prometheus exporter running on port %d (VRF %q)", config.Port, config.VRF)
		case err := <-configErr:
			if err != nil {
				log.WithError(err).Error("Configuration watcher stopped; keeping the current listener")
			} else {
				log.Warn("Configuration watcher stopped; keeping the current listener")
			}
			configErr = nil
		}
	}
}

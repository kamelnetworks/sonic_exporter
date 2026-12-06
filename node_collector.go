package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	promflag "github.com/alecthomas/kingpin/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/node_exporter/collector"
	"github.com/sirupsen/logrus"
)

type logrusSlogHandler struct {
	log    *logrus.Logger
	attrs  []slog.Attr
	groups []string
}

func (h *logrusSlogHandler) Enabled(context.Context, slog.Level) bool {
	return true
}

func (h *logrusSlogHandler) Handle(_ context.Context, record slog.Record) error {
	fields := logrus.Fields{}
	for _, attr := range h.attrs {
		fields[attr.Key] = attr.Value.Any()
	}
	record.Attrs(func(attr slog.Attr) bool {
		key := attr.Key
		for _, group := range h.groups {
			key = group + "." + key
		}
		fields[key] = attr.Value.Any()
		return true
	})

	level := logrus.DebugLevel
	switch {
	case record.Level >= slog.LevelError:
		level = logrus.ErrorLevel
	case record.Level >= slog.LevelWarn:
		level = logrus.WarnLevel
	case record.Level >= slog.LevelInfo:
		level = logrus.InfoLevel
	}
	h.log.WithFields(fields).Log(level, "node-library: "+record.Message)
	return nil
}

func (h *logrusSlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := *h
	clone.attrs = append(append([]slog.Attr{}, h.attrs...), attrs...)
	return &clone
}

func (h *logrusSlogHandler) WithGroup(name string) slog.Handler {
	clone := *h
	clone.groups = append(append([]string{}, h.groups...), name)
	return &clone
}

type NodeCollector struct {
	Collectors map[string]Collector
	log        *logrus.Logger
}

// This is how node_exporter does the same, but since it does not allow
// controlling what collectors are enabled programmatically we have to
// duplicate this logic.
func (n NodeCollector) Describe(ch chan<- *prometheus.Desc) {
}

func (n NodeCollector) Collect(ch chan<- prometheus.Metric) {
	wg := sync.WaitGroup{}
	wg.Add(len(n.Collectors))
	for name, c := range n.Collectors {
		go func(name string, c Collector) {
			if err := c.Update(ch); err != nil {
				n.log.Errorf("%s failed: %v", name, err)
			}
			wg.Done()
		}(name, c)
	}
	wg.Wait()
}

type Collector interface {
	Update(ch chan<- prometheus.Metric) error
}

type CollectorFactory func(logger *slog.Logger) (collector.Collector, error)

func NewNodeCollector(log *logrus.Logger) (*NodeCollector, error) {
	promlogger := slog.New(&logrusSlogHandler{log: log})
	nc := &NodeCollector{
		Collectors: map[string]Collector{},
		log:        log,
	}

	for _, c := range []struct {
		cf   CollectorFactory
		name string
	}{
		{collector.NewCPUCollector, "cpu"},
		{collector.NewConntrackCollector, "conntrack"},
		{collector.NewDiskstatsCollector, "diskstats"},
		{collector.NewEdacCollector, "edac"},
		{collector.NewFilesystemCollector, "filesystem"},
		{collector.NewHwMonCollector, "hwmon"},
		{collector.NewLoadavgCollector, "loadavg"},
		{collector.NewMeminfoCollector, "meminfo"},
		{collector.NewNetDevCollector, "netdev"},
		{collector.NewNetStatCollector, "netstat"},
		{collector.NewStatCollector, "stat"},
		{collector.NewTimeCollector, "time"},
		{collector.NewvmStatCollector, "vmstat"},
		{collector.NewSystemdCollector, "systemd"},
	} {
		cc, err := c.cf(promlogger)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.name, err)
		}
		nc.Collectors[c.name] = cc
	}
	return nc, nil
}

func InitNodeFlags() error {
	// Since node_exporter is not a library as such this is a pretty ugly
	// way to set it up as a library. The flags are registered by the
	// collector package and have to be parsed before the collectors are
	// constructed.
	_, err := promflag.CommandLine.Parse([]string{
		"--path.procfs", "/proc",
	})
	return err
}

package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

type queueBufferStat struct {
	desc   *prometheus.Desc
	kind   prometheus.ValueType
	prefix string
	field  string
	window string
}

var queueBufferCollect = []struct {
	nameMap string
	queue   bool
	stats   []queueBufferStat
}{
	{"COUNTERS_QUEUE_NAME_MAP", true, []queueBufferStat{
		{prometheus.NewDesc("sonic_queue_occupancy_bytes", "Current queue occupancy in bytes.", []string{"port", "queue"}, nil),
			prometheus.GaugeValue, "COUNTERS:", "SAI_QUEUE_STAT_CURR_OCCUPANCY_BYTES", ""},
		{prometheus.NewDesc("sonic_queue_dropped_packets_total", "Packets dropped by the queue.", []string{"port", "queue"}, nil),
			prometheus.CounterValue, "COUNTERS:", "SAI_QUEUE_STAT_DROPPED_PACKETS", ""},
		{prometheus.NewDesc("sonic_queue_shared_watermark_bytes", "Peak queue occupancy in the shared buffer, by SONiC watermark window.", []string{"port", "queue", "window"}, nil),
			prometheus.GaugeValue, "USER_WATERMARKS:", "SAI_QUEUE_STAT_SHARED_WATERMARK_BYTES", "user"},
		{prometheus.NewDesc("sonic_queue_shared_watermark_bytes", "Peak queue occupancy in the shared buffer, by SONiC watermark window.", []string{"port", "queue", "window"}, nil),
			prometheus.GaugeValue, "PERSISTENT_WATERMARKS:", "SAI_QUEUE_STAT_SHARED_WATERMARK_BYTES", "persistent"},
	}},
	{"COUNTERS_BUFFER_POOL_NAME_MAP", false, []queueBufferStat{
		{prometheus.NewDesc("sonic_buffer_pool_occupancy_bytes", "Current buffer-pool occupancy in bytes.", []string{"pool"}, nil),
			prometheus.GaugeValue, "COUNTERS:", "SAI_BUFFER_POOL_STAT_CURR_OCCUPANCY_BYTES", ""},
		{prometheus.NewDesc("sonic_buffer_pool_watermark_bytes", "Peak buffer-pool occupancy, by SONiC watermark window.", []string{"pool", "window"}, nil),
			prometheus.GaugeValue, "USER_WATERMARKS:", "SAI_BUFFER_POOL_STAT_WATERMARK_BYTES", "user"},
		{prometheus.NewDesc("sonic_buffer_pool_watermark_bytes", "Peak buffer-pool occupancy, by SONiC watermark window.", []string{"pool", "window"}, nil),
			prometheus.GaugeValue, "PERSISTENT_WATERMARKS:", "SAI_BUFFER_POOL_STAT_WATERMARK_BYTES", "persistent"},
	}},
}

func describeQueueBuffer(ch chan<- *prometheus.Desc) {
	for _, group := range queueBufferCollect {
		for _, stat := range group.stats {
			if stat.window != "persistent" {
				ch <- stat.desc
			}
		}
	}
}

// queue labels use the slot index from the COUNTERS_QUEUE_NAME_MAP key. This
// distinguishes unicast and multicast slots even if their SAI indexes overlap.
func queueBufferLabels(name string, queue bool) []string {
	if name == "" {
		return nil
	}
	if !queue {
		return []string{name}
	}
	port, slot, ok := strings.Cut(name, ":")
	index, err := strconv.ParseUint(slot, 10, 32)
	if !ok || port == "" || err != nil || strconv.FormatUint(index, 10) != slot {
		return nil
	}
	return []string{port, slot}
}

func (c *SonicCollector) collectQueueBuffer(ctx context.Context, ch chan<- prometheus.Metric) error {
	type pendingRead struct {
		stat   queueBufferStat
		labels []string
		value  *redis.StringCmd
	}
	for _, group := range queueBufferCollect {
		objects, err := c.counters.HGetAll(ctx, group.nameMap).Result()
		if err != nil {
			return fmt.Errorf("read %s: %w", group.nameMap, err)
		}
		if len(objects) == 0 {
			continue
		}
		pending := make([]pendingRead, 0, len(objects)*len(group.stats))
		_, err = c.counters.Pipelined(ctx, func(pipe redis.Pipeliner) error {
			for name, oid := range objects {
				labels := queueBufferLabels(name, group.queue)
				if oid == "" || labels == nil {
					continue
				}
				for _, stat := range group.stats {
					query := pipe.HGet(ctx, stat.prefix+oid, stat.field)
					pending = append(pending, pendingRead{stat, labels, query})
				}
			}
			return nil
		})
		// A missing field is expected when that statistic is not polled or
		// supported. Report other errors, including errors after a missing field.
		if err != nil && err != redis.Nil {
			return fmt.Errorf("read statistics for %s: %w", group.nameMap, err)
		}
		for _, sample := range pending {
			raw, err := sample.value.Result()
			if err == redis.Nil {
				continue
			}
			if err != nil {
				return fmt.Errorf("read %s for %v: %w", sample.stat.field, sample.labels, err)
			}
			count, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				continue
			}
			labels := sample.labels
			if sample.stat.window != "" {
				labels = append(append([]string(nil), labels...), sample.stat.window)
			}
			ch <- prometheus.MustNewConstMetric(sample.stat.desc, sample.stat.kind, float64(count), labels...)
		}
	}
	return nil
}

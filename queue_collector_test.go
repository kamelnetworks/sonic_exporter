package main

import (
	"testing"

	dto "github.com/prometheus/client_model/go"
)

func TestQueueAndBufferMetrics(t *testing.T) {
	collector, db := newFixtureCollector(t)
	db.Select(redisDBCounters)
	db.HSet("COUNTERS_QUEUE_NAME_MAP", "Ethernet0:0", "oid:0x101", "Ethernet0:3", "oid:0x102",
		"invalid", "oid:0x101")
	db.HSet("COUNTERS_BUFFER_POOL_NAME_MAP", "egress_pool", "oid:0x201", "empty_pool", "oid:0x202")
	db.HSet("COUNTERS:oid:0x101", "SAI_QUEUE_STAT_DROPPED_PACKETS", "0", "SAI_QUEUE_STAT_CURR_OCCUPANCY_BYTES", "128")
	db.HSet("COUNTERS:oid:0x102", "SAI_QUEUE_STAT_DROPPED_PACKETS", "7", "SAI_QUEUE_STAT_CURR_OCCUPANCY_BYTES", "N/A")
	db.HSet("USER_WATERMARKS:oid:0x101", "SAI_QUEUE_STAT_SHARED_WATERMARK_BYTES", "512")
	db.HSet("PERSISTENT_WATERMARKS:oid:0x101", "SAI_QUEUE_STAT_SHARED_WATERMARK_BYTES", "1024")
	db.HSet("COUNTERS:oid:0x201", "SAI_BUFFER_POOL_STAT_CURR_OCCUPANCY_BYTES", "2048")
	db.HSet("USER_WATERMARKS:oid:0x201", "SAI_BUFFER_POOL_STAT_WATERMARK_BYTES", "4096")
	db.HSet("PERSISTENT_WATERMARKS:oid:0x201", "SAI_BUFFER_POOL_STAT_WATERMARK_BYTES", "8192")

	samples := gatherSamples(t, collector)
	queue0 := map[string]string{"port": "Ethernet0", "queue": "0"}
	queue3 := map[string]string{"port": "Ethernet0", "queue": "3"}
	assertMetric(t, samples, "sonic_queue_occupancy_bytes", queue0, 128)
	assertNoMetric(t, samples, "sonic_queue_occupancy_bytes", queue3)
	assertMetric(t, samples, "sonic_queue_dropped_packets_total", queue0, 0)
	assertMetric(t, samples, "sonic_queue_dropped_packets_total", queue3, 7)
	assertMetric(t, samples, "sonic_queue_shared_watermark_bytes", map[string]string{"port": "Ethernet0", "queue": "0", "window": "user"}, 512)
	assertMetric(t, samples, "sonic_queue_shared_watermark_bytes", map[string]string{"port": "Ethernet0", "queue": "0", "window": "persistent"}, 1024)
	assertMetric(t, samples, "sonic_buffer_pool_occupancy_bytes", map[string]string{"pool": "egress_pool"}, 2048)
	assertNoMetric(t, samples, "sonic_buffer_pool_occupancy_bytes", map[string]string{"pool": "empty_pool"})
	assertMetric(t, samples, "sonic_buffer_pool_watermark_bytes", map[string]string{"pool": "egress_pool", "window": "user"}, 4096)
	assertMetric(t, samples, "sonic_buffer_pool_watermark_bytes", map[string]string{"pool": "egress_pool", "window": "persistent"}, 8192)
	for _, sample := range samples["sonic_queue_dropped_packets_total"] {
		if sample.kind != dto.MetricType_COUNTER {
			t.Fatalf("drop sample has type %s", sample.kind)
		}
	}
	for _, name := range []string{"sonic_queue_occupancy_bytes", "sonic_queue_shared_watermark_bytes", "sonic_buffer_pool_occupancy_bytes", "sonic_buffer_pool_watermark_bytes"} {
		for _, sample := range samples[name] {
			if sample.kind != dto.MetricType_GAUGE {
				t.Fatalf("%s sample has type %s", name, sample.kind)
			}
		}
	}
	assertMetric(t, samples, "sonic_db_scrape_success", map[string]string{"db": "counters"}, 1)
}

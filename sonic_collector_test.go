package main

import (
	"encoding/json"
	"math"
	"os"
	"sort"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/redis/go-redis/v9"
	"github.com/sirupsen/logrus"
)

type metricSample struct {
	labels map[string]string
	value  float64
	kind   dto.MetricType
}

func loadFixture(t *testing.T, path string) map[string]map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	var fixture map[string]map[string]string
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("parse fixture %s: %v", path, err)
	}
	return fixture
}

func seedFixture(t *testing.T, mini *miniredis.Miniredis, db int, path string) {
	t.Helper()
	mini.Select(db)
	fixture := loadFixture(t, path)
	keys := make([]string, 0, len(fixture))
	for key := range fixture {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fields := fixture[key]
		for field, value := range fields {
			mini.HSet(key, field, value)
		}
	}
}

func newFixtureCollector(t *testing.T) (*SonicCollector, *miniredis.Miniredis) {
	t.Helper()
	mini := miniredis.RunT(t)
	seedFixture(t, mini, redisDBCounters, "testdata/counters_db.json")
	seedFixture(t, mini, redisDBState, "testdata/state_db.json")

	counters := redis.NewClient(&redis.Options{Addr: mini.Addr(), DB: redisDBCounters})
	state := redis.NewClient(&redis.Options{Addr: mini.Addr(), DB: redisDBState})
	t.Cleanup(func() {
		_ = counters.Close()
		_ = state.Close()
	})

	log := logrus.New()
	return NewSonicCollector(log, counters, state), mini
}

func gatherSamples(t *testing.T, collector prometheus.Collector) map[string][]metricSample {
	t.Helper()
	registry := prometheus.NewPedanticRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("register collector: %v", err)
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}

	samples := map[string][]metricSample{}
	for _, family := range families {
		for _, metric := range family.Metric {
			labels := map[string]string{}
			for _, pair := range metric.Label {
				labels[pair.GetName()] = pair.GetValue()
			}
			var value float64
			switch family.GetType() {
			case dto.MetricType_COUNTER:
				value = metric.GetCounter().GetValue()
			case dto.MetricType_GAUGE:
				value = metric.GetGauge().GetValue()
			case dto.MetricType_UNTYPED:
				value = metric.GetUntyped().GetValue()
			default:
				t.Fatalf("unsupported metric type %s for %s", family.GetType(), family.GetName())
			}
			samples[family.GetName()] = append(samples[family.GetName()], metricSample{
				labels: labels,
				value:  value,
				kind:   family.GetType(),
			})
		}
	}
	return samples
}

func labelsMatch(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for key, value := range want {
		if got[key] != value {
			return false
		}
	}
	return true
}

func assertMetric(t *testing.T, samples map[string][]metricSample, name string, labels map[string]string, want float64) {
	t.Helper()
	for _, sample := range samples[name] {
		if labelsMatch(sample.labels, labels) {
			if math.Abs(sample.value-want) > 1e-9 {
				t.Fatalf("%s%v = %v, want %v", name, labels, sample.value, want)
			}
			return
		}
	}
	t.Fatalf("metric %s%v not found; available: %v", name, labels, samples[name])
}

func assertNoMetric(t *testing.T, samples map[string][]metricSample, name string, labels map[string]string) {
	t.Helper()
	for _, sample := range samples[name] {
		if labelsMatch(sample.labels, labels) {
			t.Fatalf("metric %s%v unexpectedly found with value %v", name, labels, sample.value)
		}
	}
}

func TestSonicCollectorFixtures(t *testing.T) {
	collector, _ := newFixtureCollector(t)
	samples := gatherSamples(t, collector)

	assertMetric(t, samples, "sonic_port_admin_status", map[string]string{"port": "Ethernet0", "alias": "Ethernet0"}, 1)
	assertMetric(t, samples, "sonic_port_oper_status", map[string]string{"port": "Ethernet4", "alias": "Ethernet4"}, 0)
	assertMetric(t, samples, "sonic_port_speed_bps", map[string]string{"port": "Ethernet4", "alias": "Ethernet4"}, 400000000000)
	assertMetric(t, samples, "sonic_port_mtu_bytes", map[string]string{"port": "Ethernet0", "alias": "Ethernet0"}, 9100)

	assertMetric(t, samples, "sonic_port_rx_bytes_total", map[string]string{"port": "Ethernet0"}, 123456789)
	assertMetric(t, samples, "sonic_port_tx_bytes_total", map[string]string{"port": "Ethernet4"}, 333)
	assertMetric(t, samples, "sonic_port_rx_errors_total", map[string]string{"port": "Ethernet0"}, 9)
	assertNoMetric(t, samples, "sonic_port_rx_errors_total", map[string]string{"port": "Ethernet4"})
	assertMetric(t, samples, "sonic_port_pfc_rx_packets_total", map[string]string{"port": "Ethernet0", "priority": "3"}, 300)
	assertMetric(t, samples, "sonic_port_pfc_tx_packets_total", map[string]string{"port": "Ethernet4", "priority": "0"}, 2)

	assertMetric(t, samples, "sonic_acl_rule_packets_total", map[string]string{"table": "ACL-IPV4", "rule": "PERMIT-IPV4"}, 6904131400)
	assertMetric(t, samples, "sonic_acl_rule_bytes_total", map[string]string{"table": "ACL-IPV4", "rule": "PERMIT-IPV4"}, 4317106062485)
	assertMetric(t, samples, "sonic_acl_rule_packets_total", map[string]string{"table": "ACL-CTRLPLANE-V4", "rule": "PERMIT-METRIC"}, 42)

	assertMetric(t, samples, "sonic_transceiver_present", map[string]string{"port": "Ethernet0"}, 1)
	assertMetric(t, samples, "sonic_transceiver_temperature_celsius", map[string]string{"port": "Ethernet0"}, 35.5)
	assertMetric(t, samples, "sonic_transceiver_voltage_volts", map[string]string{"port": "Ethernet0"}, 3.3)
	assertMetric(t, samples, "sonic_transceiver_rx_power_dbm", map[string]string{"port": "Ethernet0", "lane": "1"}, 0.5)
	assertMetric(t, samples, "sonic_transceiver_tx_power_dbm", map[string]string{"port": "Ethernet0", "lane": "2"}, -1.2)
	assertMetric(t, samples, "sonic_transceiver_rx_bias_ma", map[string]string{"port": "Ethernet0", "lane": "1"}, 6.1)
	assertMetric(t, samples, "sonic_transceiver_tx_bias_ma", map[string]string{"port": "Ethernet0", "lane": "1"}, 6.2)
	assertNoMetric(t, samples, "sonic_transceiver_rx_power_dbm", map[string]string{"port": "Ethernet0", "lane": "2"})

	assertMetric(t, samples, "sonic_psu_present", map[string]string{"psu": "PSU 1"}, 1)
	assertMetric(t, samples, "sonic_psu_status", map[string]string{"psu": "PSU 2"}, 0)
	assertMetric(t, samples, "sonic_psu_temperature_celsius", map[string]string{"psu": "PSU 1"}, 30)
	assertMetric(t, samples, "sonic_psu_power_watts", map[string]string{"psu": "PSU 1"}, 96)
	assertMetric(t, samples, "sonic_psu_input_voltage_volts", map[string]string{"psu": "PSU 1"}, 220.25)
	assertNoMetric(t, samples, "sonic_psu_temperature_celsius", map[string]string{"psu": "PSU 2"})

	assertMetric(t, samples, "sonic_fan_present", map[string]string{"fan": "Fantray1 fan 1"}, 1)
	assertMetric(t, samples, "sonic_fan_status", map[string]string{"fan": "Fantray2 fan 1"}, 0)
	assertMetric(t, samples, "sonic_fan_speed_percent", map[string]string{"fan": "Fantray1 fan 1"}, 60)
	assertMetric(t, samples, "sonic_fan_speed_target_percent", map[string]string{"fan": "Fantray1 fan 1"}, 65)
	assertMetric(t, samples, "sonic_fan_under_speed", map[string]string{"fan": "Fantray1 fan 1"}, 0)
	assertNoMetric(t, samples, "sonic_fan_speed_percent", map[string]string{"fan": "Fantray2 fan 1"})

	assertMetric(t, samples, "sonic_temperature_celsius", map[string]string{"sensor": "CPU Thermal"}, 45)
	assertMetric(t, samples, "sonic_temperature_high_threshold_celsius", map[string]string{"sensor": "CPU Thermal"}, 80)
	assertMetric(t, samples, "sonic_temperature_low_threshold_celsius", map[string]string{"sensor": "CPU Thermal"}, 0)
	assertMetric(t, samples, "sonic_temperature_critical_high_threshold_celsius", map[string]string{"sensor": "CPU Thermal"}, 100)
	assertMetric(t, samples, "sonic_temperature_critical_low_threshold_celsius", map[string]string{"sensor": "CPU Thermal"}, -10)
	assertMetric(t, samples, "sonic_temperature_warning_status", map[string]string{"sensor": "CPU Thermal"}, 0)
	assertNoMetric(t, samples, "sonic_temperature_celsius", map[string]string{"sensor": "Board Thermal"})

	assertMetric(t, samples, "sonic_db_scrape_success", map[string]string{"db": "counters"}, 1)
	assertMetric(t, samples, "sonic_db_scrape_success", map[string]string{"db": "state"}, 1)
}

func TestSonicCollectorUnavailableDatabase(t *testing.T) {
	collector, mini := newFixtureCollector(t)
	mini.Close()
	samples := gatherSamples(t, collector)

	assertMetric(t, samples, "sonic_db_scrape_success", map[string]string{"db": "counters"}, 0)
	assertMetric(t, samples, "sonic_db_scrape_success", map[string]string{"db": "state"}, 0)
}

func TestSplitACLRuleID(t *testing.T) {
	for _, test := range []struct {
		input string
		table string
		rule  string
	}{
		{"ACL-IPV4:PERMIT-IPV4", "ACL-IPV4", "PERMIT-IPV4"},
		{"ACL-IPV4|PERMIT-IPV4", "ACL-IPV4", "PERMIT-IPV4"},
		{"PERMIT-IPV4", "", "PERMIT-IPV4"},
	} {
		table, rule := splitACLRuleID(test.input)
		if table != test.table || rule != test.rule {
			t.Fatalf("splitACLRuleID(%q) = (%q, %q), want (%q, %q)", test.input, table, rule, test.table, test.rule)
		}
	}
}

package main

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"github.com/sirupsen/logrus"
)

const (
	// The database container creates these tables in COUNTERS_DB and STATE_DB.
	tableCountersPortNameMap = "COUNTERS_PORT_NAME_MAP"
	tableACLCounterRuleMap   = "ACL_COUNTER_RULE_MAP"
	tableCounters            = "COUNTERS"

	tablePort                = "PORT_TABLE"
	tableTransceiverInfo     = "TRANSCEIVER_INFO"
	tableTransceiverDOM      = "TRANSCEIVER_DOM_SENSOR"
	tablePSUInfo             = "PSU_INFO"
	tableFanInfo             = "FAN_INFO"
	tableTemperatureInfo     = "TEMPERATURE_INFO"
	keySeparator             = "|"
	defaultCollectorTimeout  = 10 * time.Second
	aclCounterPacketsField   = "SAI_ACL_COUNTER_ATTR_PACKETS"
	aclCounterBytesField     = "SAI_ACL_COUNTER_ATTR_BYTES"
	transceiverPowerUnitName = "power"
	transceiverBiasUnitName  = "bias"
)

var (
	transceiverLaneFieldRE = regexp.MustCompile(`^(rx|tx)([1-8])(power|bias)$`)

	descPortAdminStatus = prometheus.NewDesc(
		"sonic_port_admin_status",
		"Administrative status of the port (1 = up, 0 = down).",
		[]string{"port", "alias"}, nil,
	)
	descPortOperStatus = prometheus.NewDesc(
		"sonic_port_oper_status",
		"Operational status of the port (1 = up, 0 = down).",
		[]string{"port", "alias"}, nil,
	)
	descPortSpeedBPS = prometheus.NewDesc(
		"sonic_port_speed_bps",
		"Configured port speed in bits per second.",
		[]string{"port", "alias"}, nil,
	)
	descPortMTUBytes = prometheus.NewDesc(
		"sonic_port_mtu_bytes",
		"Configured port MTU in bytes.",
		[]string{"port", "alias"}, nil,
	)

	portCounterSpecs = []struct {
		desc  *prometheus.Desc
		field string
	}{
		{prometheus.NewDesc("sonic_port_rx_bytes_total", "Received bytes on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_OCTETS"},
		{prometheus.NewDesc("sonic_port_tx_bytes_total", "Transmitted bytes on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_OUT_OCTETS"},
		{prometheus.NewDesc("sonic_port_rx_unicast_packets_total", "Received unicast packets on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_UCAST_PKTS"},
		{prometheus.NewDesc("sonic_port_tx_unicast_packets_total", "Transmitted unicast packets on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_OUT_UCAST_PKTS"},
		{prometheus.NewDesc("sonic_port_rx_multicast_packets_total", "Received multicast packets on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_MULTICAST_PKTS"},
		{prometheus.NewDesc("sonic_port_tx_multicast_packets_total", "Transmitted multicast packets on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_OUT_MULTICAST_PKTS"},
		{prometheus.NewDesc("sonic_port_rx_broadcast_packets_total", "Received broadcast packets on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_BROADCAST_PKTS"},
		{prometheus.NewDesc("sonic_port_tx_broadcast_packets_total", "Transmitted broadcast packets on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_OUT_BROADCAST_PKTS"},
		{prometheus.NewDesc("sonic_port_rx_discards_total", "Received packets discarded on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_DISCARDS"},
		{prometheus.NewDesc("sonic_port_tx_discards_total", "Transmitted packets discarded on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_OUT_DISCARDS"},
		{prometheus.NewDesc("sonic_port_rx_errors_total", "Received packet errors on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_ERRORS"},
		{prometheus.NewDesc("sonic_port_tx_errors_total", "Transmitted packet errors on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_OUT_ERRORS"},
		{prometheus.NewDesc("sonic_port_rx_pause_packets_total", "Received PAUSE packets on the port.", []string{"port"}, nil), "SAI_PORT_STAT_PAUSE_RX_PKTS"},
		{prometheus.NewDesc("sonic_port_tx_pause_packets_total", "Transmitted PAUSE packets on the port.", []string{"port"}, nil), "SAI_PORT_STAT_PAUSE_TX_PKTS"},
		{prometheus.NewDesc("sonic_port_rx_fec_correctable_frames_total", "Received FEC-correctable frames on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_FEC_CORRECTABLE_FRAMES"},
		{prometheus.NewDesc("sonic_port_rx_fec_uncorrectable_frames_total", "Received FEC-uncorrectable frames on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_FEC_NOT_CORRECTABLE_FRAMES"},
		{prometheus.NewDesc("sonic_port_rx_fec_symbol_errors_total", "Received FEC symbol errors on the port.", []string{"port"}, nil), "SAI_PORT_STAT_IF_IN_FEC_SYMBOL_ERRORS"},
	}

	descPortPFCRxPackets = prometheus.NewDesc(
		"sonic_port_pfc_rx_packets_total",
		"Received PFC packets on the port, by priority.",
		[]string{"port", "priority"}, nil,
	)
	descPortPFCTxPackets = prometheus.NewDesc(
		"sonic_port_pfc_tx_packets_total",
		"Transmitted PFC packets on the port, by priority.",
		[]string{"port", "priority"}, nil,
	)

	descTransceiverPresent = prometheus.NewDesc(
		"sonic_transceiver_present",
		"Whether a transceiver is present in the port (1 = present).",
		[]string{"port"}, nil,
	)
	descTransceiverTemperature = prometheus.NewDesc(
		"sonic_transceiver_temperature_celsius",
		"Transceiver temperature in degrees Celsius.",
		[]string{"port"}, nil,
	)
	descTransceiverVoltage = prometheus.NewDesc(
		"sonic_transceiver_voltage_volts",
		"Transceiver supply voltage in volts.",
		[]string{"port"}, nil,
	)
	descTransceiverRxPower = prometheus.NewDesc(
		"sonic_transceiver_rx_power_dbm",
		"Transceiver receive optical power in dBm, by lane.",
		[]string{"port", "lane"}, nil,
	)
	descTransceiverTxPower = prometheus.NewDesc(
		"sonic_transceiver_tx_power_dbm",
		"Transceiver transmit optical power in dBm, by lane.",
		[]string{"port", "lane"}, nil,
	)
	descTransceiverRxBias = prometheus.NewDesc(
		"sonic_transceiver_rx_bias_ma",
		"Transceiver receive bias current in mA, by lane.",
		[]string{"port", "lane"}, nil,
	)
	descTransceiverTxBias = prometheus.NewDesc(
		"sonic_transceiver_tx_bias_ma",
		"Transceiver transmit bias current in mA, by lane.",
		[]string{"port", "lane"}, nil,
	)

	descPSUPresent = prometheus.NewDesc(
		"sonic_psu_present",
		"Whether the PSU is present (1 = present).",
		[]string{"psu"}, nil,
	)
	descPSUStatus = prometheus.NewDesc(
		"sonic_psu_status",
		"PSU status (1 = OK, 0 = fault).",
		[]string{"psu"}, nil,
	)
	psuGaugeSpecs = []struct {
		desc  *prometheus.Desc
		field string
	}{
		{prometheus.NewDesc("sonic_psu_temperature_celsius", "PSU temperature in degrees Celsius.", []string{"psu"}, nil), "temp"},
		{prometheus.NewDesc("sonic_psu_voltage_volts", "PSU output voltage in volts.", []string{"psu"}, nil), "voltage"},
		{prometheus.NewDesc("sonic_psu_current_amperes", "PSU output current in amperes.", []string{"psu"}, nil), "current"},
		{prometheus.NewDesc("sonic_psu_power_watts", "PSU output power in watts.", []string{"psu"}, nil), "power"},
		{prometheus.NewDesc("sonic_psu_input_voltage_volts", "PSU input voltage in volts.", []string{"psu"}, nil), "input_voltage"},
		{prometheus.NewDesc("sonic_psu_input_current_amperes", "PSU input current in amperes.", []string{"psu"}, nil), "input_current"},
		{prometheus.NewDesc("sonic_psu_max_power_watts", "PSU maximum power in watts.", []string{"psu"}, nil), "max_power"},
	}

	descFanPresent = prometheus.NewDesc(
		"sonic_fan_present",
		"Whether the fan is present (1 = present).",
		[]string{"fan"}, nil,
	)
	descFanStatus = prometheus.NewDesc(
		"sonic_fan_status",
		"Fan status (1 = OK, 0 = fault).",
		[]string{"fan"}, nil,
	)
	descFanSpeedPercent = prometheus.NewDesc(
		"sonic_fan_speed_percent",
		"Fan speed as a percentage of maximum speed.",
		[]string{"fan"}, nil,
	)
	descFanSpeedTargetPercent = prometheus.NewDesc(
		"sonic_fan_speed_target_percent",
		"Fan target speed as a percentage of maximum speed.",
		[]string{"fan"}, nil,
	)
	descFanUnderSpeed = prometheus.NewDesc(
		"sonic_fan_under_speed",
		"Whether the fan is running below its target speed (1 = yes).",
		[]string{"fan"}, nil,
	)
	descFanOverSpeed = prometheus.NewDesc(
		"sonic_fan_over_speed",
		"Whether the fan is running above its target speed (1 = yes).",
		[]string{"fan"}, nil,
	)

	descTemperature = prometheus.NewDesc(
		"sonic_temperature_celsius",
		"Temperature sensor reading in degrees Celsius.",
		[]string{"sensor"}, nil,
	)
	descTemperatureHigh = prometheus.NewDesc(
		"sonic_temperature_high_threshold_celsius",
		"High temperature warning threshold in degrees Celsius.",
		[]string{"sensor"}, nil,
	)
	descTemperatureLow = prometheus.NewDesc(
		"sonic_temperature_low_threshold_celsius",
		"Low temperature warning threshold in degrees Celsius.",
		[]string{"sensor"}, nil,
	)
	descTemperatureCriticalHigh = prometheus.NewDesc(
		"sonic_temperature_critical_high_threshold_celsius",
		"Critical high temperature threshold in degrees Celsius.",
		[]string{"sensor"}, nil,
	)
	descTemperatureCriticalLow = prometheus.NewDesc(
		"sonic_temperature_critical_low_threshold_celsius",
		"Critical low temperature threshold in degrees Celsius.",
		[]string{"sensor"}, nil,
	)
	descTemperatureWarning = prometheus.NewDesc(
		"sonic_temperature_warning_status",
		"Whether the temperature sensor is in a warning state (1 = warning).",
		[]string{"sensor"}, nil,
	)

	descACLRulePackets = prometheus.NewDesc(
		"sonic_acl_rule_packets_total",
		"Packets matched by the ACL rule.",
		[]string{"table", "rule"}, nil,
	)
	descACLRuleBytes = prometheus.NewDesc(
		"sonic_acl_rule_bytes_total",
		"Bytes matched by the ACL rule.",
		[]string{"table", "rule"}, nil,
	)

	descDBScrapeSuccess = prometheus.NewDesc(
		"sonic_db_scrape_success",
		"Whether the exporter successfully scraped the SONiC database (1 = success).",
		[]string{"db"}, nil,
	)
)

type SonicCollector struct {
	log      *logrus.Logger
	counters redis.Cmdable
	state    redis.Cmdable
	timeout  time.Duration
}

func NewSonicCollector(log *logrus.Logger, counters, state redis.Cmdable) *SonicCollector {
	return &SonicCollector{
		log:      log,
		counters: counters,
		state:    state,
		timeout:  defaultCollectorTimeout,
	}
}

func (c *SonicCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- descPortAdminStatus
	ch <- descPortOperStatus
	ch <- descPortSpeedBPS
	ch <- descPortMTUBytes
	for _, spec := range portCounterSpecs {
		ch <- spec.desc
	}
	ch <- descPortPFCRxPackets
	ch <- descPortPFCTxPackets

	ch <- descTransceiverPresent
	ch <- descTransceiverTemperature
	ch <- descTransceiverVoltage
	ch <- descTransceiverRxPower
	ch <- descTransceiverTxPower
	ch <- descTransceiverRxBias
	ch <- descTransceiverTxBias

	ch <- descPSUPresent
	ch <- descPSUStatus
	for _, spec := range psuGaugeSpecs {
		ch <- spec.desc
	}

	ch <- descFanPresent
	ch <- descFanStatus
	ch <- descFanSpeedPercent
	ch <- descFanSpeedTargetPercent
	ch <- descFanUnderSpeed
	ch <- descFanOverSpeed

	ch <- descTemperature
	ch <- descTemperatureHigh
	ch <- descTemperatureLow
	ch <- descTemperatureCriticalHigh
	ch <- descTemperatureCriticalLow
	ch <- descTemperatureWarning

	describeQueueBuffer(ch)

	ch <- descACLRulePackets
	ch <- descACLRuleBytes
	ch <- descDBScrapeSuccess
}

func (c *SonicCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()

	countersOK := true
	if err := c.collectPortCounters(ctx, ch); err != nil {
		c.log.WithError(err).Error("Failed to collect port counters")
		countersOK = false
	}
	if err := c.collectACLCounters(ctx, ch); err != nil {
		c.log.WithError(err).Error("Failed to collect ACL counters")
		countersOK = false
	}

	if err := c.collectQueueBuffer(ctx, ch); err != nil {
		c.log.WithError(err).Error("Failed to collect queue and buffer counters")
		countersOK = false
	}

	stateOK := true
	if err := c.collectPortStatus(ctx, ch); err != nil {
		c.log.WithError(err).Error("Failed to collect port status")
		stateOK = false
	}
	if err := c.collectTransceivers(ctx, ch); err != nil {
		c.log.WithError(err).Error("Failed to collect transceiver metrics")
		stateOK = false
	}
	if err := c.collectPSUs(ctx, ch); err != nil {
		c.log.WithError(err).Error("Failed to collect PSU metrics")
		stateOK = false
	}
	if err := c.collectFans(ctx, ch); err != nil {
		c.log.WithError(err).Error("Failed to collect fan metrics")
		stateOK = false
	}
	if err := c.collectTemperatures(ctx, ch); err != nil {
		c.log.WithError(err).Error("Failed to collect temperature metrics")
		stateOK = false
	}

	ch <- prometheus.MustNewConstMetric(descDBScrapeSuccess, prometheus.GaugeValue, boolToFloat(countersOK), "counters")
	ch <- prometheus.MustNewConstMetric(descDBScrapeSuccess, prometheus.GaugeValue, boolToFloat(stateOK), "state")
}

func (c *SonicCollector) collectPortCounters(ctx context.Context, ch chan<- prometheus.Metric) error {
	ports, err := c.counters.HGetAll(ctx, tableCountersPortNameMap).Result()
	if err != nil {
		return fmt.Errorf("read %s: %w", tableCountersPortNameMap, err)
	}

	for port, oid := range ports {
		if oid == "" {
			continue
		}
		fields, err := c.counters.HGetAll(ctx, tableCounters+":"+oid).Result()
		if err != nil {
			c.log.WithError(err).WithField("port", port).Warn("Failed to read port counters")
			continue
		}
		for _, spec := range portCounterSpecs {
			if value, ok := parseFloat(fields[spec.field]); ok {
				ch <- prometheus.MustNewConstMetric(spec.desc, prometheus.CounterValue, value, port)
			}
		}
		for priority := 0; priority < 8; priority++ {
			rxField := fmt.Sprintf("SAI_PORT_STAT_PFC_%d_RX_PKTS", priority)
			if value, ok := parseFloat(fields[rxField]); ok {
				ch <- prometheus.MustNewConstMetric(descPortPFCRxPackets, prometheus.CounterValue, value, port, strconv.Itoa(priority))
			}
			txField := fmt.Sprintf("SAI_PORT_STAT_PFC_%d_TX_PKTS", priority)
			if value, ok := parseFloat(fields[txField]); ok {
				ch <- prometheus.MustNewConstMetric(descPortPFCTxPackets, prometheus.CounterValue, value, port, strconv.Itoa(priority))
			}
		}
	}
	return nil
}

func (c *SonicCollector) collectACLCounters(ctx context.Context, ch chan<- prometheus.Metric) error {
	rules, err := c.counters.HGetAll(ctx, tableACLCounterRuleMap).Result()
	if err != nil {
		return fmt.Errorf("read %s: %w", tableACLCounterRuleMap, err)
	}

	for ruleID, oid := range rules {
		if oid == "" {
			continue
		}
		fields, err := c.counters.HGetAll(ctx, tableCounters+":"+oid).Result()
		if err != nil {
			c.log.WithError(err).WithField("rule", ruleID).Warn("Failed to read ACL counters")
			continue
		}
		table, rule := splitACLRuleID(ruleID)
		if packets, ok := parseFloat(fields[aclCounterPacketsField]); ok {
			ch <- prometheus.MustNewConstMetric(descACLRulePackets, prometheus.CounterValue, packets, table, rule)
		}
		if bytes, ok := parseFloat(fields[aclCounterBytesField]); ok {
			ch <- prometheus.MustNewConstMetric(descACLRuleBytes, prometheus.CounterValue, bytes, table, rule)
		}
	}
	return nil
}

func splitACLRuleID(ruleID string) (string, string) {
	// ACL_COUNTER_RULE_MAP is keyed with the COUNTERS_DB table separator,
	// which is ":" in database_config.json. Support the CONFIG_DB style "|"
	// separator as well for older images.
	for _, separator := range []string{"|", ":"} {
		if idx := strings.Index(ruleID, separator); idx > 0 {
			return ruleID[:idx], ruleID[idx+1:]
		}
	}
	return "", ruleID
}

func (c *SonicCollector) collectPortStatus(ctx context.Context, ch chan<- prometheus.Metric) error {
	keys, err := scanKeys(ctx, c.state, tablePort+keySeparator+"*")
	if err != nil {
		return fmt.Errorf("scan %s: %w", tablePort, err)
	}
	for _, key := range keys {
		port := trimTableKey(key, tablePort)
		fields, err := c.state.HGetAll(ctx, key).Result()
		if err != nil {
			c.log.WithError(err).WithField("port", port).Warn("Failed to read port status")
			continue
		}
		alias := fields["alias"]
		if alias == "" {
			alias = port
		}
		if value, ok := parseStatus(fields["admin_status"]); ok {
			ch <- prometheus.MustNewConstMetric(descPortAdminStatus, prometheus.GaugeValue, value, port, alias)
		}
		operStatus := fields["oper_status"]
		if operStatus == "" {
			// portmgrd publishes the netdev state in STATE_DB; orchagent's
			// oper_status field lives in APPL_DB.
			operStatus = fields["netdev_oper_status"]
		}
		if value, ok := parseStatus(operStatus); ok {
			ch <- prometheus.MustNewConstMetric(descPortOperStatus, prometheus.GaugeValue, value, port, alias)
		}
		if value, ok := parseFloat(fields["speed"]); ok {
			// SONiC stores port speed in Mbps in PORT_TABLE.
			ch <- prometheus.MustNewConstMetric(descPortSpeedBPS, prometheus.GaugeValue, value*1e6, port, alias)
		}
		if value, ok := parseFloat(fields["mtu"]); ok {
			ch <- prometheus.MustNewConstMetric(descPortMTUBytes, prometheus.GaugeValue, value, port, alias)
		}
	}
	return nil
}

func (c *SonicCollector) collectTransceivers(ctx context.Context, ch chan<- prometheus.Metric) error {
	infoKeys, err := scanKeys(ctx, c.state, tableTransceiverInfo+keySeparator+"*")
	if err != nil {
		return fmt.Errorf("scan %s: %w", tableTransceiverInfo, err)
	}
	for _, key := range infoKeys {
		port := trimTableKey(key, tableTransceiverInfo)
		ch <- prometheus.MustNewConstMetric(descTransceiverPresent, prometheus.GaugeValue, 1, port)
	}

	domKeys, err := scanKeys(ctx, c.state, tableTransceiverDOM+keySeparator+"*")
	if err != nil {
		return fmt.Errorf("scan %s: %w", tableTransceiverDOM, err)
	}
	for _, key := range domKeys {
		port := trimTableKey(key, tableTransceiverDOM)
		fields, err := c.state.HGetAll(ctx, key).Result()
		if err != nil {
			c.log.WithError(err).WithField("port", port).Warn("Failed to read transceiver DOM data")
			continue
		}
		if value, ok := parseFloat(fields["temperature"]); ok {
			ch <- prometheus.MustNewConstMetric(descTransceiverTemperature, prometheus.GaugeValue, value, port)
		}
		if value, ok := parseFloat(fields["voltage"]); ok {
			ch <- prometheus.MustNewConstMetric(descTransceiverVoltage, prometheus.GaugeValue, value, port)
		}
		for field, value := range fields {
			match := transceiverLaneFieldRE.FindStringSubmatch(field)
			if match == nil {
				continue
			}
			floatValue, ok := parseFloat(value)
			if !ok {
				continue
			}
			direction, lane, unit := match[1], match[2], match[3]
			switch {
			case direction == "rx" && unit == transceiverPowerUnitName:
				ch <- prometheus.MustNewConstMetric(descTransceiverRxPower, prometheus.GaugeValue, floatValue, port, lane)
			case direction == "tx" && unit == transceiverPowerUnitName:
				ch <- prometheus.MustNewConstMetric(descTransceiverTxPower, prometheus.GaugeValue, floatValue, port, lane)
			case direction == "rx" && unit == transceiverBiasUnitName:
				ch <- prometheus.MustNewConstMetric(descTransceiverRxBias, prometheus.GaugeValue, floatValue, port, lane)
			case direction == "tx" && unit == transceiverBiasUnitName:
				ch <- prometheus.MustNewConstMetric(descTransceiverTxBias, prometheus.GaugeValue, floatValue, port, lane)
			}
		}
	}
	return nil
}

func (c *SonicCollector) collectPSUs(ctx context.Context, ch chan<- prometheus.Metric) error {
	keys, err := scanKeys(ctx, c.state, tablePSUInfo+keySeparator+"*")
	if err != nil {
		return fmt.Errorf("scan %s: %w", tablePSUInfo, err)
	}
	for _, key := range keys {
		psu := trimTableKey(key, tablePSUInfo)
		fields, err := c.state.HGetAll(ctx, key).Result()
		if err != nil {
			c.log.WithError(err).WithField("psu", psu).Warn("Failed to read PSU data")
			continue
		}
		if value, ok := parseStatus(fields["presence"]); ok {
			ch <- prometheus.MustNewConstMetric(descPSUPresent, prometheus.GaugeValue, value, psu)
		}
		if value, ok := parseStatus(fields["status"]); ok {
			ch <- prometheus.MustNewConstMetric(descPSUStatus, prometheus.GaugeValue, value, psu)
		}
		for _, spec := range psuGaugeSpecs {
			if value, ok := parseFloat(fields[spec.field]); ok {
				ch <- prometheus.MustNewConstMetric(spec.desc, prometheus.GaugeValue, value, psu)
			}
		}
	}
	return nil
}

func (c *SonicCollector) collectFans(ctx context.Context, ch chan<- prometheus.Metric) error {
	keys, err := scanKeys(ctx, c.state, tableFanInfo+keySeparator+"*")
	if err != nil {
		return fmt.Errorf("scan %s: %w", tableFanInfo, err)
	}
	for _, key := range keys {
		fan := trimTableKey(key, tableFanInfo)
		fields, err := c.state.HGetAll(ctx, key).Result()
		if err != nil {
			c.log.WithError(err).WithField("fan", fan).Warn("Failed to read fan data")
			continue
		}
		if value, ok := parseStatus(fields["presence"]); ok {
			ch <- prometheus.MustNewConstMetric(descFanPresent, prometheus.GaugeValue, value, fan)
		}
		if value, ok := parseStatus(fields["status"]); ok {
			ch <- prometheus.MustNewConstMetric(descFanStatus, prometheus.GaugeValue, value, fan)
		}
		if value, ok := parseFloat(fields["speed"]); ok {
			ch <- prometheus.MustNewConstMetric(descFanSpeedPercent, prometheus.GaugeValue, value, fan)
		}
		if value, ok := parseFloat(fields["speed_target"]); ok {
			ch <- prometheus.MustNewConstMetric(descFanSpeedTargetPercent, prometheus.GaugeValue, value, fan)
		}
		if value, ok := parseStatus(fields["is_under_speed"]); ok {
			ch <- prometheus.MustNewConstMetric(descFanUnderSpeed, prometheus.GaugeValue, value, fan)
		}
		if value, ok := parseStatus(fields["is_over_speed"]); ok {
			ch <- prometheus.MustNewConstMetric(descFanOverSpeed, prometheus.GaugeValue, value, fan)
		}
	}
	return nil
}

func (c *SonicCollector) collectTemperatures(ctx context.Context, ch chan<- prometheus.Metric) error {
	keys, err := scanKeys(ctx, c.state, tableTemperatureInfo+keySeparator+"*")
	if err != nil {
		return fmt.Errorf("scan %s: %w", tableTemperatureInfo, err)
	}
	for _, key := range keys {
		sensor := trimTableKey(key, tableTemperatureInfo)
		fields, err := c.state.HGetAll(ctx, key).Result()
		if err != nil {
			c.log.WithError(err).WithField("sensor", sensor).Warn("Failed to read temperature data")
			continue
		}
		for desc, field := range map[*prometheus.Desc]string{
			descTemperature:             "temperature",
			descTemperatureHigh:         "high_threshold",
			descTemperatureLow:          "low_threshold",
			descTemperatureCriticalHigh: "critical_high_threshold",
			descTemperatureCriticalLow:  "critical_low_threshold",
		} {
			if value, ok := parseFloat(fields[field]); ok {
				ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, sensor)
			}
		}
		if value, ok := parseStatus(fields["warning_status"]); ok {
			ch <- prometheus.MustNewConstMetric(descTemperatureWarning, prometheus.GaugeValue, value, sensor)
		}
	}
	return nil
}

func scanKeys(ctx context.Context, client redis.Cmdable, match string) ([]string, error) {
	var (
		cursor uint64
		keys   []string
	)
	for {
		batch, next, err := client.Scan(ctx, cursor, match, 256).Result()
		if err != nil {
			return nil, err
		}
		keys = append(keys, batch...)
		cursor = next
		if cursor == 0 {
			return keys, nil
		}
	}
}

func trimTableKey(key, table string) string {
	prefix := table + keySeparator
	return strings.TrimPrefix(key, prefix)
}

func parseFloat(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "N/A") || strings.EqualFold(value, "nan") {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

func parseStatus(value string) (float64, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "up", "true", "enabled", "ok", "1":
		return 1, true
	case "down", "false", "disabled", "0":
		return 0, true
	default:
		return 0, false
	}
}

func boolToFloat(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

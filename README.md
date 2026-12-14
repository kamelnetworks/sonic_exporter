# sonic_exporter

Prometheus exporter for the SONiC network operating system, packaged as a
`sonic-package-manager` extension for SONiC 202611.

The exporter combines two sets of metrics:

* **Data plane:** SONiC `COUNTERS_DB` and `STATE_DB` tables (ports, ACL rules,
  transceivers, PSUs, fans and temperature sensors).
* **Control plane:** [`node_exporter`](https://github.com/prometheus/node_exporter/)
  collectors tuned for running inside a SONiC container (CPU, memory, disks,
  network and related host metrics).

The image is published to the public GHCR registry as
`ghcr.io/kamelnetworks/sonic_exporter`.

## Requirements

* SONiC 202611 or later with `sonic-package-manager`.
* Docker with access to the SONiC database container. The package manager
  automatically bind-mounts the database socket directory into extension
  containers as `/var/run/redis`.
* Prometheus (or another scraper) that can reach the switch over the management
  VRF, if the exporter is configured to listen there.

## Install with `sonic-package-manager`

The image tags are release versions without a leading `v`. Replace `VERSION`
with the release you want to install:

```shell
VERSION=0.4.0

sudo sonic-package-manager install \
  --from-repository "ghcr.io/kamelnetworks/sonic_exporter:${VERSION}" \
  --enable
```

The manifest installs a systemd service named `sonic_exporter`, adds the
`sonic_exporter` entry to the `FEATURE` table and makes the `config
sonic-exporter` CLI plugin available. Check it with:

```shell
show feature status | grep sonic_exporter
systemctl status sonic_exporter
```

The exporter listens on **TCP port 9893** by default. Metrics are available at
`http://<switch-management-address>:9893/metrics`.

### Listen in the management VRF

By default the listening socket is created in the default VRF. To bind it to
the management VRF:

```shell
sudo config sonic-exporter vrf mgmt
```

Use `none` to return to the default VRF:

```shell
sudo config sonic-exporter vrf none
```

The exporter watches `CONFIG_DB` and recreates its listening socket in-process
when `SONIC_EXPORTER|default` changes. The service stays running; no manual
restart is needed after either the CLI command or a direct `sonic-db-cli`
write.

If the CLI plugin is not available (for example because installation used
`--skip-host-plugins`), write the same configuration directly:

```shell
sudo sonic-db-cli CONFIG_DB HSET "SONIC_EXPORTER|default" port 9893
sudo sonic-db-cli CONFIG_DB HSET "SONIC_EXPORTER|default" vrf mgmt
```

### Redis authentication and sockets

The exporter reads SONiC's database socket at `/var/run/redis/redis.sock`
(`COUNTERS_DB` = 2, `CONFIG_DB` = 4, `STATE_DB` = 6). It does not require a
TCP Redis port to be exposed.

If the deployment uses Redis AUTH, the password is read from
`/var/run/redis/auth/passwd`. The file contents are never logged. If the file
does not exist, or authentication with it fails, the exporter retries without
a password for compatibility with images that do not configure Redis AUTH.

The socket and password file locations can be overridden with:

* `SONIC_REDIS_SOCKET`
* `SONIC_REDIS_PASSWORD_FILE`

### Upgrade and uninstall

```shell
sudo sonic-package-manager install --from-repository \
  "ghcr.io/kamelnetworks/sonic_exporter:${VERSION}" --enable

sudo sonic-package-manager uninstall sonic_exporter
```

Uninstall removes the systemd unit, the `FEATURE` entry and the CLI plugin.

## Metrics

All data-plane metrics use the `sonic_` namespace.

### Ports

| Metric | Labels | Description |
| --- | --- | --- |
| `sonic_port_admin_status` | `port`, `alias` | Administrative status (1 = up) |
| `sonic_port_oper_status` | `port`, `alias` | Operational status (1 = up) |
| `sonic_port_speed_bps` | `port`, `alias` | Configured speed in bits/s |
| `sonic_port_mtu_bytes` | `port`, `alias` | Configured MTU |
| `sonic_port_rx_bytes_total` / `sonic_port_tx_bytes_total` | `port` | Bytes received/transmitted |
| `sonic_port_rx_unicast_packets_total` / `sonic_port_tx_unicast_packets_total` | `port` | Unicast packets |
| `sonic_port_rx_multicast_packets_total` / `sonic_port_tx_multicast_packets_total` | `port` | Multicast packets |
| `sonic_port_rx_broadcast_packets_total` / `sonic_port_tx_broadcast_packets_total` | `port` | Broadcast packets |
| `sonic_port_rx_discards_total` / `sonic_port_tx_discards_total` | `port` | Discarded packets |
| `sonic_port_rx_errors_total` / `sonic_port_tx_errors_total` | `port` | Packet errors |
| `sonic_port_rx_pause_packets_total` / `sonic_port_tx_pause_packets_total` | `port` | PAUSE packets |
| `sonic_port_rx_fec_correctable_frames_total` | `port` | FEC-correctable frames |
| `sonic_port_rx_fec_uncorrectable_frames_total` | `port` | FEC-uncorrectable frames |
| `sonic_port_rx_fec_symbol_errors_total` | `port` | FEC symbol errors |
| `sonic_port_pfc_rx_packets_total` / `sonic_port_pfc_tx_packets_total` | `port`, `priority` | PFC packets per priority |

### Egress queues and buffer pools

| Metric | Labels | Source |
| --- | --- | --- |
| `sonic_queue_occupancy_bytes` | `port`, `queue` | Current queue occupancy |
| `sonic_queue_dropped_packets_total` | `port`, `queue` | Queue drop counter |
| `sonic_queue_shared_watermark_bytes` | `port`, `queue`, `window` | Shared buffer peak per queue |
| `sonic_buffer_pool_occupancy_bytes` | `pool` | Current buffer-pool occupancy |
| `sonic_buffer_pool_watermark_bytes` | `pool`, `window` | Buffer-pool peak |

`queue` is the slot index from `COUNTERS_QUEUE_NAME_MAP`. The two watermark
windows, `user` and `persistent`, use the same COUNTERS_DB tables as the SONiC
watermark CLI. A series is present when its statistic is available in
COUNTERS_DB. The exporter only reads these values, so scraping does not clear
a watermark.

### ACL rules

ACL counters come from `COUNTERS_DB` (`ACL_COUNTER_RULE_MAP` and the
`COUNTERS:<oid>` entries) and cover data-plane ACL rules such as control-plane
and IP ACLs.

| Metric | Labels | Description |
| --- | --- | --- |
| `sonic_acl_rule_packets_total` | `table`, `rule` | Packets matched by the ACL rule |
| `sonic_acl_rule_bytes_total` | `table`, `rule` | Bytes matched by the ACL rule |

### Transceivers

| Metric | Labels | Description |
| --- | --- | --- |
| `sonic_transceiver_present` | `port` | Transceiver presence (1 = present) |
| `sonic_transceiver_temperature_celsius` | `port` | Module temperature |
| `sonic_transceiver_voltage_volts` | `port` | Supply voltage |
| `sonic_transceiver_rx_power_dbm` / `sonic_transceiver_tx_power_dbm` | `port`, `lane` | Optical power per lane |
| `sonic_transceiver_rx_bias_ma` / `sonic_transceiver_tx_bias_ma` | `port`, `lane` | Bias current per lane |

### PSUs, fans and temperature

| Metric | Labels | Description |
| --- | --- | --- |
| `sonic_psu_present` / `sonic_psu_status` | `psu` | Presence and health |
| `sonic_psu_temperature_celsius` | `psu` | PSU temperature |
| `sonic_psu_voltage_volts` / `sonic_psu_current_amperes` / `sonic_psu_power_watts` | `psu` | Output voltage, current and power |
| `sonic_psu_input_voltage_volts` / `sonic_psu_input_current_amperes` | `psu` | Input voltage and current |
| `sonic_psu_max_power_watts` | `psu` | Maximum rated power |
| `sonic_fan_present` / `sonic_fan_status` | `fan` | Presence and health |
| `sonic_fan_speed_percent` / `sonic_fan_speed_target_percent` | `fan` | Current and target speed, as a percentage of maximum |
| `sonic_fan_under_speed` / `sonic_fan_over_speed` | `fan` | Speed warnings |
| `sonic_temperature_celsius` | `sensor` | Temperature reading |
| `sonic_temperature_high_threshold_celsius` / `sonic_temperature_low_threshold_celsius` | `sensor` | Warning thresholds |
| `sonic_temperature_critical_high_threshold_celsius` / `sonic_temperature_critical_low_threshold_celsius` | `sensor` | Critical thresholds |
| `sonic_temperature_warning_status` | `sensor` | Warning state |

### Exporter health and build information

| Metric | Labels | Description |
| --- | --- | --- |
| `sonic_db_scrape_success` | `db` | Whether the last `counters`/`state` scrape succeeded |
| `sonic_exporter_build_info` | version, revision, Go/library versions | Exporter build information |

The control-plane metrics are the standard `node_*` metrics provided by the
node exporter libraries.

## Development

```shell
make test     # unit tests, including fixture database dumps in testdata/
make vet
make build
```

Collector tests use normalized `COUNTERS_DB` and `STATE_DB` dumps from
`testdata/` and run against an in-memory Redis server, so they do not need a
switch or a running database container.

Container image builds are performed by CI. Pushing a tag matching `v*`
publishes `ghcr.io/kamelnetworks/sonic_exporter:<version>` (without the leading
`v`) after the tests pass.

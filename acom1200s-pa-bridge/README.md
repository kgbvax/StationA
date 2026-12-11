# acom1200s-pa-bridge

A Go service that bridges an **ACOM 600S / 1200S linear amplifier** to the
station MQTT bus using the station integration model (slot `muehle/hf/pa`). It
reads the amplifier's proprietary serial protocol over a USB-serial adapter,
publishes a canonical PA state snapshot, and accepts `/cmd` intent to switch
operating mode and select the active band.

It is part of the Mühle station automation ecosystem; see `../docs/` for the shared integration model and conventions.

## Requirements

- ACOM 600S or 1200S amplifier connected via a USB-serial adapter (Prolific, vendor `067b`)
- MQTT broker (the station broker on scmino, `192.168.1.178:1883`, which `deploy.sh` seeds)
- (Optional) Home Assistant — discovery is now rendered by the standalone
  `hadiscovery` consumer from this bridge's `expose` block; the legacy embedded
  discovery is gated off by default (model §9)

## Build & run

```sh
go build ./cmd/acom1200s-pa-bridge                 # local build
./deploy.sh                               # cross-compile for the Pi and install as a systemd service
```

> **Upgrading from the legacy `acombridge` install?** Run the one-time migration
> **before** the first `./deploy.sh` so the new service keeps the real config + MQTT
> password instead of seeded defaults:
> ```sh
> ./migrate-from-acombridge.sh            # on the old host: stop/disable old service, copy config+env
>                                         # (rewrites ACOMBRIDGE_ -> ACOM1200S_PA_BRIDGE_ on device),
> ./deploy.sh                             # then install acom1200s-pa-bridge (seed-once keeps migrated files)
> ```

| Flag | Default | Description |
|------|---------|-------------|
| `-config` | `/etc/acom1200s-pa-bridge/config.toml` | Path to TOML configuration file |
| `-log.level` | (from config) | `debug` \| `info` \| `warn` \| `error` |
| `-debug` | `false` | Hex-dump all serial I/O to stderr |

The service auto-reconnects to the broker and reopens the serial port on a
port fault (exponential backoff). While the amplifier is off the port stays
open and the bridge re-sends enable-telemetry every 3 s (also while the amp
reports OFF/RESET/INIT), so the amp streams again within seconds of power-on.

## Configuration

All non-secret settings live in a TOML file (`config.example.toml` is a fully
annotated starting point). The binary works without one — built-in defaults are
used when the file is absent. The MQTT password is **not** in the TOML; it is
loaded from the `ACOM1200S_PA_BRIDGE_MQTT_PASSWORD` environment variable (systemd
`EnvironmentFile`), so it never appears in the unit file or process command line.

```sh
sudo mkdir -p /etc/acom1200s-pa-bridge
sudo cp config.example.toml /etc/acom1200s-pa-bridge/config.toml
# /etc/acom1200s-pa-bridge/acom1200s-pa-bridge.env  (0600):
#   ACOM1200S_PA_BRIDGE_MQTT_PASSWORD="..."
```

| Key | Default | Description |
|-----|---------|-------------|
| `mqtt.broker` | `tcp://127.0.0.1:1883` | MQTT broker URL (`deploy.sh` seeds `tcp://192.168.1.178:1883`) |
| `mqtt.site` / `station` / `slot` | `muehle` / `hf` / `pa` | Station-model slot addressing |
| `mqtt.location` | `bauwagen` | Physical location label (in `/meta`) |
| `mqtt.user` | `hf` | MQTT username |
| `mqtt.password` | _(empty — use EnvironmentFile)_ | MQTT password |
| `mqtt.discovery_prefix` | `homeassistant` | Legacy embedded HA discovery prefix |
| `mqtt.publish_ha_discovery` | `false` | Gate legacy embedded HA discovery (model §9) |
| `serial.port` | `/dev/serial/by-id/…Prolific…` | Serial port device path |
| `serial.avg_time_ms` | `1` | Forward-power moving-average window in ms (`1` = no averaging) |
| `device.model` / `serial` / `link` | `ACOM 1200S` / `""` / `serial` | Identity published in `/meta` |
| `host` | `scmino` | Compute node (in `/meta`; `deploy.sh` seeds `scmino`) |
| `log.level` | `info` | Log level |

## MQTT

acom1200s-pa-bridge publishes the station three-plane topics under `<site>/<station>/<slot>`:

```
muehle/hf/pa/meta      retained  birth certificate (capabilities + expose)
muehle/hf/pa/state     retained  live PA state JSON snapshot
muehle/hf/pa/status    retained  online | offline (LWT — the bridge, not the amp)
muehle/hf/pa/cmd       not retained  set_mode | set_band intent
```

### `/state`

Published on every telemetry frame. Canonical fields only — raw firmware strings
live in the `pa_state` diagnostic and `error` fields, never in `mode`/`keyed`/`fault`.

```json
{
  "ts":            "2026-07-10T18:30:00Z",
  "mode":          "operate",
  "band":          "20m",
  "keyed":         "tx",
  "fwd_power_w":   600,
  "rfl_power_w":   3,
  "temp_c":        42.1,
  "swr":           1.2,
  "fault":         "none",
  "pa_state":      "OPR/TX",
  "device_online": true,
  "error":         ""
}
```

| Field | Unit | Description |
|-------|------|-------------|
| `mode` | — | `operate` \| `standby` (canonical) |
| `band` | — | Canonical band label (`160m` … `6m`; no 60m on the ACOM 1200S) |
| `keyed` | — | `rx` \| `tx` \| `inhibited` (canonical) |
| `fwd_power_w` | W | Forward power, time-averaged |
| `rfl_power_w` | W | Reflected power |
| `temp_c` | °C | Heat-sink temperature |
| `swr` | ratio | Standing wave ratio |
| `fault` | — | `none` \| `swr` \| `temp` \| `reflected` \| `other` (canonical) |
| `pa_state` | — | Raw firmware mode (diagnostic): `OPR/RX`, `OPR/TX`, `STANDBY`, `OFF`, … |
| `device_online` | bool | `true` while the serial loop has data; `false` when the port is lost |
| `error` | — | Verbatim fault message when `fault != none` |

### `/cmd`

```json
{"action": "set_mode", "value": "operate"}
{"action": "set_mode", "value": "standby"}
{"action": "set_band", "value": "20m"}
```

Band changes walk the amplifier from its current band to the target using
next/prev serial commands (the protocol exposes only relative band changes).
See `docs/pa-mqtt-api.md` for the full contract and the firmware→canonical
mapping.

### Home Assistant discovery

Discovery is rendered by the standalone `hadiscovery` consumer from this
bridge's `expose` block in `/meta` (preferred, model §9). The legacy embedded
discovery is retained but gated behind `mqtt.publish_ha_discovery = false`
(default off); set it `true` only as a migration fallback.

## Protocol reference

`docs/ACOM A600S A1200S Serial Protocol V1.3.pdf` — the authoritative source
for frame layout and byte offsets used in `internal/acom/parser.go`.

## Station model and shared conventions

| Document | Path |
|---|---|
| Station integration model (§7.1 PA slot) | `../docs/station-integration-model.md` |
| Config and secrets convention | `../docs/conventions/config-and-secrets.md` |
| Deployment convention (serial: "udev rule for USB-serial devices") | `../docs/conventions/deployment.md` |
| Canonical band/mode vocabulary | `../docs/conventions/band-mode-reference.md` |
| PA slot MQTT schema | `docs/pa-mqtt-api.md` |

## License

Copyright © 2026 Ingomar Otter.

Licensed under the GNU Affero General Public License v3.0 or later
(SPDX: `AGPL-3.0-or-later`) — see [LICENSE](LICENSE).

# CLAUDE.md — ompower-pa-bridge

ompower-pa-bridge connects an OM Power OM2000A+ linear amplifier to MQTT. It uses the
station integration model and the same PA contract as acom1200s-pa-bridge
(`../acom1200s-pa-bridge/docs/pa-mqtt-api.md`). The bridge reads the amplifier over its
LAN module, a Lantronix XPort, on TCP port 10001. It publishes a canonical PA state
snapshot and accepts `set_mode` on `/cmd` when the configuration allows it.

Status: on `muehle/hf/pa` on scmino since 2026-12-27, when the OM2000A+ replaced the ACOM
1200S. The amplifier is at `192.168.1.77`. `set_mode` works: the operate key `O`
was confirmed on 2026-12-28, and `allow_mode` is true on scmino.

The vendor publishes no protocol. `docs/ompower-device-protocol.md` holds the protocol.
It was recovered from the vendor program HF PA Manager 3.41 (AmpMan.exe) for
interoperability. Read that document before you change anything in `internal/om`.

---

## Commands

```bash
go build ./cmd/ompower-pa-bridge   # local build
go test ./...                      # unit tests, no network and no hardware
go test -race ./...                # tests with the race detector
go vet ./...
gofmt -s -w .
./deploy.sh                        # cross-compile, copy to scmino, install the systemd unit
```

CLI flags:

| Flag | Default | Description |
|------|---------|-------------|
| `-config` | `/etc/ompower-pa-bridge/config.toml` | Path to the TOML configuration file |
| `-log.level` | from the configuration | `debug`, `info`, `warn` or `error` |
| `-debug` | `false` | Log all amplifier I/O |

Environment variables override the file: `OMPOWER_PA_BRIDGE_MQTT_{BROKER,CLIENT_ID,USER,PASSWORD,SITE,STATION,SLOT}`,
`OMPOWER_PA_BRIDGE_AMP_ADDRESS` and `OMPOWER_PA_BRIDGE_AMP_PORT`. The systemd unit
reads the MQTT password from `/etc/ompower-pa-bridge/ompower-pa-bridge.env`.

---

## Architecture

| Package | Job |
|---------|-----|
| `internal/config` | TOML loader, defaults, environment overrides, validation (rejects port 9999) |
| `internal/om` | Protocol: `parser.go` splits the `;` tokens and decodes the binary meter frame, `status.go` keeps the amplifier status, `codes.go` holds the fault and warning texts, `device.go` holds the TCP session (login, polling, `SetMode`) |
| `internal/bridge` | Maps the amplifier status to the PA contract, `/meta`, `/state` with change filter, `/cmd` dispatch |
| `cmd/ompower-pa-bridge` | Wiring: MQTT connection, reconnect loop with backoff, command worker |

One TCP session runs at a time. The session logs in (`C`, then `?`, then `1` for the
INFO reply), polls `?` every second, adds `T` and `F` every fifth poll, and sends `I`
every 250 ms while the amplifier transmits. If the amplifier sends nothing for 10 s,
the session ends and the reconnect loop dials again. On shutdown the bridge sends `C`
to release the amplifier.

The bridge never sends these commands:

- `^` (hard-fault reset). The operator resets a hard fault at the amplifier.
- Anything on TCP port 9999. That port is the XPort configuration menu.

---

## Differences from the ACOM contract

The topics and the `/state` fields are the same as on the ACOM bridge. Consumers need no
change when this bridge takes over `hf/pa`. These points differ:

| Point | ACOM bridge | This bridge |
|-------|-------------|-------------|
| `/meta.device.link` | `serial` | `lan` |
| `band_source` | `rf_sense` | `cat` (the amplifier follows the transceiver) |
| `rf_sample` | `false` | `true` |
| `set_band` | sends the band to the amplifier | ignored, logged at debug level |
| `set_mode` | always writable | writable only when `[control] allow_mode = true` |
| `set_power` | removed | `on` / `off`, soft power, writable only when `[control] allow_power = true` |
| `/state.warmup_s`, `/state.cooldown_s` | not present | seconds left, only during the warm-up or cool-down |
| `/state.warning` | not present | warning text from the amplifier, omitted when empty |
| `power` when the amplifier is off | `device_online` false | `power` "off" while the XPort answers |

All amplifier faults map to `fault` "other". The fault text goes into `error`, as
cleartext with the raw code, for example "screen current is too high (FA6)". `warning` has the
same form. The texts are in `internal/om/codes.go`. Meter
values and SWR are only published while `keyed` is `tx`.

---

## Operation

The XPort accepts one TCP client. While HF PA Manager (`AmpMan.exe` on bwpc) is connected,
the XPort refuses the bridge, and `/state` shows `device_online` false with "connection
refused". Close HF PA Manager to give the port to the bridge. The bridge tries again at
intervals of 60 s or less. To use HF PA Manager, stop the bridge on scmino first:
`sudo systemctl stop ompower-pa-bridge`.

If acom1200s-pa-bridge is active on the same slot, `deploy.sh` stops with an error. Two
bridges on one slot share the MQTT client id and overwrite each other's `/state`.

`O` is a toggle. `SetMode` sends it only when the mode differs, the PA is warmed up and it does
not transmit. For 1 s after a send, `SetMode` sends no second `O`, so repeated presses do not
switch back.

`SetPower` sends `Y` (on, 180 s warm-up) or `Z` (off, the PA cools down first), as the power
button of HF PA Manager does. It refuses `off` while the PA transmits and `on` after a hard fault.
Both were confirmed on the real PA on 2026-12-28. The cool-down took 12 s with a cold PA (24 °C).

The PLC relay (`hf/switch` `set_pa`) is not wired to the amplifier yet, so power goes
through `set_power` or the switch at the amplifier. The powerseq step `wait-pa-power-on` is disabled on scmino
until then. See "PA relay not wired" in `../docs/known-issues.md`.

---

## Open points

The protocol document lists them in detail. A packet capture of the vendor program must
answer these questions:

- What does the reply to `#` look like on this firmware?
- Does the fast meter frame decode correctly while the amplifier transmits?
- Which number in the INFO reply is the serial number?

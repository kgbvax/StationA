# m5stamp-hf-ctrl

Firmware for **M5 Stamp PLC #1** (StamPLC K141: ESP32-S3 + AW9523B expander, 4
relays + 8 DIs) for the Mühle station automation ecosystem. The PLC publishes
one station integration-model slot:

| Slot | Role | Relays | Purpose |
|------|------|--------|---------|
| `muehle/hf/switch` | `switch` | 3 (PA remote-on), 4 (TRX remote-on) | PA / TRX remote-on control lines; read-write |

Relays 1 and 2 are unused and stay de-energized. The PLC has no TX interlock.
Until 2026-12-07 it also published `muehle/hf/pa-arm`, an "arm relay" on
relay 1. That relay was never wired, so the slot was removed.

See `CLAUDE.md` for architecture and `docs/m5stamp-hf-ctrl-mqtt-api.md` for the
on-the-wire contract. Shared conventions live in `../docs/`.

---

## Build / flash

This is embedded firmware (Arduino C++ / PlatformIO), not a Go service — no
`go.mod`, no `deploy.sh`. Flash over USB from a workstation with PlatformIO:

```bash
cp src/secrets.example.h src/secrets.h   # then edit: WIFI_*, MQTT_*, DEVICE_*
pio run                                   # build
pio run -t upload                         # flash
pio device monitor                        # serial monitor
```

---

## Configuration

Non-secret config is compile-time in `src/config.h` (slot address, relay
map, MQTT and UI timing). Secrets live in `src/secrets.h`
(gitignored — see `src/secrets.example.h`). This is the embedded-firmware
secrets pattern, distinct from the Go services' systemd EnvironmentFile; see
`../docs/conventions/config-and-secrets.md`.

## License

Copyright © 2026 Ingomar Otter.

Licensed under the GNU Affero General Public License v3.0 or later
(SPDX: `AGPL-3.0-or-later`) — see [LICENSE](LICENSE).

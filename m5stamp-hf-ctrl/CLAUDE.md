# CLAUDE.md — m5stamp-hf-ctrl

`m5stamp-hf-ctrl` is the firmware for **M5 Stamp PLC #1** (StamPLC K141: ESP32-S3
+ AW9523B I²C expander @0x59, 4 relays + 8 digital inputs). The PLC publishes
one station integration-model slot:

| Slot | Role | Relays | What it does |
|------|------|--------|--------------|
| `muehle/hf/switch` | `switch` | 3 (PA remote-on), 4 (TRX remote-on) | asserts the PA / TRX "remote-on" control lines; read-write |

Relays 1 and 2 are unused and stay de-energized. The PLC has no TX interlock and
subscribes nothing but its own `hf/switch/cmd`. Until 2026-12-07 it also
published `muehle/hf/pa-arm`, an "arm relay" on relay 1 with an arm permit and
interlock gates (`src/arm.h`). Relay 1 was never wired to the PA or to a
TX-inhibit line, so the slot was removed (`docs/known-issues.md`, first entry).
Do not bring it back without a confirmed wiring.

This is embedded firmware (Arduino C++ / PlatformIO), not a Go service on a
station Pi. It therefore uses its **own gitignored secrets file** (`src/secrets.h`,
copied from `src/secrets.example.h`) — **not** the systemd EnvironmentFile
convention, which is scoped to the Go services (see
`../docs/conventions/config-and-secrets.md`).

---

## Commands

```bash
pio run                       # build firmware (resolves lib_deps via PlatformIO)
pio run -t upload             # build + flash over USB (default env)
pio run -t upload -e m5stamp-plc1-ota            # build + flash over-the-air
pio device monitor            # serial monitor (115200)
./deploy.sh usb [port]        # build + flash over USB, auto-detects port
./deploy.sh ota [host]        # build + flash over-the-air (default host: m5stamp-plc-1.local)
```

First-time: copy the secrets template and fill it in:

```bash
cp src/secrets.example.h src/secrets.h
$EDITOR src/secrets.h     # WIFI_SSID, WIFI_PASSWORD, MQTT_*, OTA_PASSWORD, DEVICE_*
```

`src/secrets.h` is gitignored; the build includes it via `#include "secrets.h"`
in `main.cpp`.

> **No Go toolchain here.** This project has no `go.mod` and no tests. It is
> flashed to the PLC over USB/OTA from a workstation with PlatformIO installed;
> the PLC then runs standalone on the station WiFi. The first flash after adding
> OTA support must be USB, because the previously running firmware has no OTA
> listener.

---

## Architecture

**Data flow:** MQTT bus → PubSubClient → main.cpp (switch state) → relay
HAL (M5StamPLC) → relays; and relays read back → main.cpp → MQTT.

1. `src/main.cpp` — WiFi connect, the slot state machine, the `/cmd`
   handler, the front-panel buttons/LCD, and the `/meta` + `/state` publishers.
1a. `src/ui.h` — front-panel LCD drawing: pure `ui::Model` → `ui::paint`
   (repaints only what changed). `tools/lcd-preview/render.sh` renders it on the
   desktop (SDL2 + the M5GFX that `pio run` fetched) to
   `tools/lcd-preview/out/sheet.png` — no hardware, no flash.
2. `src/mqtt_slot.h` — `SlotMqtt`: one MQTT connection per slot, with its
   own **LWT** on `<slot>/status`. The connect hook runs in the same call as
   the dial, so the meta/state publish is never skipped.
3. `src/relay.h` — thin relay HAL over the `M5StamPLC` library; the single
   integration seam against the hardware library.
4. `src/config.h` — non-secret compile-time config (slot address, relay map,
   MQTT buffer size and timeouts, UI timing).
5. `src/secrets.h` (gitignored) / `src/secrets.example.h` — WiFi + MQTT
   credentials + device identity.

**Front panel:** A = no function, B = PA remote-on, C = TRX remote-on. The LCD
has one column over each button (`ui::BTN_CX` in `src/ui.h` if the case puts the
buttons elsewhere). Column A is blank. Columns B and C show **PA power** and
**TRX power**, each with a key badge (`B turn off`) that says what a press does
now. A strip across the top shows the node label and the link (MQTT / WiFi / no
link).

**Relays at boot:** `relayInit()` opens all four relays. Relays 1 and 2 are
never energized after that.

**Concurrency:** single-threaded Arduino `loop()`. The `SlotMqtt` instance is
driven each iteration; PubSubClient callbacks run synchronously
within `client_.loop()`, so no locking is needed. State mutation from callbacks
is safe-by-construction (no preemption).

---

## MQTT topics

```
muehle/hf/switch/meta     retained  birth certificate (capabilities + expose)
muehle/hf/switch/state    retained  { pa, trx, device_online, ts }
muehle/hf/switch/status   retained  online | offline (LWT — this PLC, this slot)
muehle/hf/switch/cmd      retained   set_pa | set_trx intent (self-healing §8)
```

`/cmd` is **retained** (self-healing steady-state, model §8): on reconnect the
broker replays the last command and the firmware re-applies it. See
`docs/m5stamp-hf-ctrl-mqtt-api.md` for the full on-the-wire contract.

---

## Configuration and secrets

Non-secret config is compile-time in `src/config.h` (slot address, relay
map, MQTT and UI timing). Secrets live in `src/secrets.h`
(gitignored):

```cpp
// src/secrets.h
#define WIFI_SSID     "..."
#define WIFI_PASSWORD "..."
#define MQTT_HOST     "192.168.1.178"   // station broker on scmino (since 2026-10-03)
#define MQTT_PORT     1883
#define MQTT_USER     "hf"
#define MQTT_PASSWORD "..."
#define DEVICE_MODEL  "M5Stamp PLC"
#define DEVICE_SERIAL "m5stamp-plc-1"
```

This is the **embedded-firmware secrets pattern** (like the ant-switch
ESPHome `secrets.yaml`), distinct from the Go services' EnvironmentFile. See
`../docs/conventions/config-and-secrets.md`.

---

## Station model and shared conventions

Shared documentation lives in `../docs/` (this component is a subdirectory of the stationa monorepo).

| Document | Path |
|---|---|
| Station integration model (§4 `switch` role, §7.1 slot blocks) | `../docs/station-integration-model.md` |
| Config and secrets convention (embedded-firmware pattern) | `../docs/conventions/config-and-secrets.md` |
| Bridge-naming convention | `../docs/conventions/naming.md` |

This firmware implements the `muehle/hf/switch` slot and must conform to those
conventions. Component-specific schema lives in
`docs/m5stamp-hf-ctrl-mqtt-api.md`.
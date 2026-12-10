# MQTT schema — m5stamp-hf-ctrl

This document describes the MQTT interface exposed by **m5stamp-hf-ctrl**, the
M5 Stamp PLC #1 firmware. It implements one station integration-model
slot, `muehle/hf/switch`. It is the authoritative on-the-wire contract — derived from
`src/main.cpp`, `src/mqtt_slot.h`, and `src/config.h`.

---

## 1. Connection

| Property | Value |
|----------|-------|
| Protocol | MQTT 3.1.1 (plain TCP, `scmino:1883`) |
| Authentication | Username/password (`hf` user) |
| Clean session | false; retained `/cmd` is replayed on every reconnect (self-heal) |
| Auto-reconnect | handled in `loop()` (WiFi + MQTT client) |
| Client ID | `muehle-switch` |
| Connections | one PubSubClient with its own LWT |

---

## 2. Topic addressing

All topics are addressed `<site>/<station>/<slot>/<suffix>`. The site is
`muehle` (hardcoded in `config.h`); the slot is under `hf/`.

| Suffix | Retained | Direction | Purpose |
|--------|----------|-----------|---------|
| `/meta` | yes | PLC → bus | birth certificate: identity + capabilities + `expose` |
| `/state` | yes | PLC → bus | live state (JSON snapshot) |
| `/status` | yes | broker LWT | liveness of **this PLC, this slot**: `online` / `offline` |
| `/cmd` | **yes** | bus → PLC | desired state (self-healing steady-state, §8) |

`/cmd` is **retained**: it holds steady-state intent. On
reconnect the broker replays the last command and the firmware re-applies it.

---

## 3. `muehle/hf/switch` — remote-on relays

Role `switch`. Non-exclusive multi-channel relay (relays 3 & 4 of the PLC).

### `/meta`

```json
{
  "schema": "1.0",
  "role": "switch",
  "device": { "model": "M5Stamp PLC", "serial": "m5stamp-plc-1" },
  "link": "wifi",
  "host": "embedded",
  "capabilities": {
    "channels": ["pa", "trx"],
    "exclusive": false,
    "kind": { "pa": "remote_on", "trx": "remote_on" },
    "relay_map": { "pa": 3, "trx": 4 }
  },
  "expose": {
    "device": { "name": "M5Stamp PLC", "model": "M5Stamp PLC", "manufacturer": "M5Stack" },
    "fields": [
      { "key": "pa",  "name": "PA remote-on",  "type": "enum", "options": ["on","off"], "writable": true,
        "command": { "action": "set_pa",  "value_key": "value", "value_type": "string" } },
      { "key": "trx", "name": "TRX remote-on", "type": "enum", "options": ["on","off"], "writable": true,
        "command": { "action": "set_trx", "value_key": "value", "value_type": "string" } }
    ]
  }
}
```

### `/state`

```json
{ "ts": 123456, "pa": "on", "trx": "off", "device_online": true }
```

`pa` / `trx` are the **actual** relay positions, read back from relays 3 & 4
(not the last command). `ts` is PLC uptime ms (no RTC — a monotonic freshness
marker). `device_online` is the PLC itself (true while it is publishing).

### `/cmd`

```json
{ "action": "set_pa",  "value": "on" }
{ "action": "set_trx", "value": "off" }
```

Each drives the named relay and publishes a new `/state` with the readback
position. `set_pa` drives relay 3; `set_trx` drives relay 4. The argument rides
under the conventional `value` key (stationa /cmd convention).

---

## 4. `/status` — liveness

Retained, driven by the MQTT LWT: `online` while the
connection is up, `offline` when the PLC dies (or the will fires). This is
liveness of the **PLC**, not the controlled device — the relay/PA reachability
is `device_online` in `/state`.
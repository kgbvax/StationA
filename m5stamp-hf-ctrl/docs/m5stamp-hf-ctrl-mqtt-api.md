# MQTT schema — m5stamp-hf-ctrl

This document describes the MQTT interface exposed by **m5stamp-hf-ctrl**, the
M5 Stamp PLC #1 firmware. It implements one station integration-model slot,
`muehle/hf/switch`. It is the authoritative on-the-wire contract, derived from
`src/main.cpp`, `src/mqtt_slot.h` and `src/config.h`.

Until 2026-12-07 the PLC also published `muehle/hf/pa-arm`, an "arm relay" on
relay 1 with an arm permit and interlock gates. Relay 1 was never wired to the
PA or to a TX-inhibit line, so that slot was removed. Relays 1 and 2 are unused
and stay de-energized.

---

## 1. Connection

| Property | Value |
|----------|-------|
| Protocol | MQTT 3.1.1 (plain TCP, `MQTT_HOST` in `secrets.h` — the scmino broker `192.168.1.178:1883` since 2026-10-03) |
| Authentication | Username/password (`hf` user) |
| Clean session | true (PubSubClient 2.8 forces it); `/cmd` is re-subscribed on each reconnect and the retained `/cmd` is replayed (self-heal) |
| Auto-reconnect | handled in `loop()` (WiFi + one MQTT client) |
| Client ID | `muehle-switch` |
| Connections | one (one PubSubClient per slot, with its own LWT) |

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

`/cmd` is **retained**: it holds steady-state intent. On reconnect the broker
replays the last command and the firmware re-applies it. The firmware
subscribes no other topic.

---

## 3. `muehle/hf/switch` — remote-on relays

Role `switch`. Non-exclusive multi-channel relay (relays 3 & 4 of the PLC).

### `/meta`

```json
{
  "schema": "1.0",
  "role": "switch",
  "device": { "model": "M5Stamp PLC", "serial": "m5stamp-plc-1", "firmware": "76b2291" },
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

`value` is `"on"`/`"off"` (case-insensitive) or a JSON bool; any other value is
dropped and the relay is left unchanged (it used to switch the relay off).

Each drives the named relay and publishes a new `/state` with the readback
position. `set_pa` drives relay 3; `set_trx` drives relay 4. The argument rides
under the conventional `value` key (stationa /cmd convention).

**PA power defaults off after a reboot.** All relays open at boot, and
`/cmd` is one retained topic holding only the last action, so its replay
would re-power whichever relay was commanded last. On the first connect after
boot the PLC therefore publishes the retained intent `set_pa off` itself and
ignores `set_pa on` until that echo comes back (10 s fallback). PA power then
needs an explicit `set_pa on` (console, powerseq START, button B). A later
reconnect without a reboot replays as before. TRX is not forced: the replay
lands before the boot `set_pa off`, so TRX comes back on if `set_trx on` was
the last retained action at reboot (seen live 2026-10-12) — and stays off if
the last action was anything else, including a previous boot's `set_pa off`.

---

`device.firmware` is the `git describe --always --dirty` of the checkout the
image was built from (`tools/fw_version.py`) — a `-dirty` or stale
hash on the bus means the PLC is not running a committed `origin/main` build.

## 4. `/status` — liveness

Retained, driven by the MQTT LWT: `online` while the
connection is up, `offline` when the PLC dies (or the will fires). This is
liveness of the **PLC**, not the controlled device — the relay/PA reachability
is `device_online` in `/state`.
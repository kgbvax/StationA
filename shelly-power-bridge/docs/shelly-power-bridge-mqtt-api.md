# MQTT schema — shelly-power-bridge

This document describes the MQTT interface exposed by **shelly-power-bridge**
(the Shelly Gen2+ smart-plug bridge). shelly-power-bridge implements the
site-level `power` slots of the station integration model
(`../../docs/station-integration-model.md`, §4 `power` role, §7.0).

It fronts Shelly Gen2+ plugs (Plus / Mini / Pro / Gen3; at Mühle two Shelly Plug
S Gen3) and, per slot with `generation = "gen1"`, Gen1 plugs (at Mühle the TRX PSU
Plug S, §7) that are themselves MQTT clients on the same broker. The bridge
subscribes to their **native** topics and translates to/from the canonical
station topics. It is the authoritative on-the-wire contract — derived from `internal/bridge/bridge.go` and
`internal/shelly/shelly.go`.

---

## 1. Connection

| Property | Value |
|----------|-------|
| Protocol | MQTT 3.1.1 (plain TCP; `deploy.sh` seeds `tcp://192.168.1.178:1883`, the scmino broker the Shelly plugs publish to) |
| Authentication | Username/password (`hf` user) |
| Clean session | false (`CleanSession=false`); retained `/cmd` is replayed on every reconnect (self-heal) |
| Auto-reconnect | yes (`SetAutoReconnect`) |
| Client ID | one per `[[slot]]`, `<site>-<station>-<slot>` (e.g. `muehle-power-psu-13v8`) |

The bridge is **compound**: one process fronts N Shelies, each `[[slot]]`
running its own paho client with its own LWT. MQTT 3.1.1 allows only one Will
per client, so one client per slot is what makes a process death fire every
slot's will at once (no stale-online gap).

The initial connect is ctx-aware: a SIGTERM while the broker is unreachable
interrupts the connect (it does not hang until systemd SIGKILL).

---

## 2. Topic addressing

All canonical topics are addressed as:

```
<site>/<station>/<slot>/<suffix>
```

The site comes from `[mqtt].site` (`muehle`); each `[[slot]]` sets its own
`station` and `slot`. For the site-level power layer these are `station="power"`,
`slot="psu-13v8"|"antennas"|"shack-pc-mains"`. For example:

```
muehle/power/psu-13v8/meta     muehle/power/antennas/meta
muehle/power/psu-13v8/state    muehle/power/antennas/state
muehle/power/psu-13v8/status   muehle/power/antennas/status
muehle/power/psu-13v8/cmd      muehle/power/antennas/cmd
```

Site is **mandatory** (model §2/§8.1) — `Validate` refuses to start if it is
empty, and refuses duplicate slot addresses.

| Suffix | Retained | Direction | Purpose |
|--------|----------|-----------|---------|
| `/meta` | yes | component → bus | birth certificate: identity + capabilities + `expose` |
| `/state` | yes | component → bus | live power state (JSON snapshot) |
| `/status` | yes | broker LWT | liveness of **the bridge client**: `online` / `offline` |
| `/cmd` | **yes** | bus → component | desired power intent; self-healing steady-state (model §8 exception) |

`/cmd` is **retained** (the self-healing steady-state exception): a power slot
holds an on/off intent. On reconnect the broker replays the last command and
the bridge re-applies it, so the Shelly converges to the intended state even
after a bridge restart. The bridge also re-applies the last intent when the
Shelly itself reconnects (a live, non-retained `<id>/online` = `true`): the
native RPC is not retained, so after a site power cut the bridge's replay can
reach the broker before the Shelly does and be lost, leaving the relay at its
power-on default. The Shelly's own native announce is the confirmation
(fire-and-observe).

---

## 3. `/meta` — birth certificate

Retained. Published on every (re)connect.

```json
{
  "schema": "1.0",
  "role": "power",
  "device": { "model": "Shelly Plug S", "serial": "shellyplug-s-A71704" },
  "link": "wifi",
  "location": "bauwagen",
  "host": "scmino",
  "capabilities": {
    "fail_safe": "on",
    "feeds": ["hf/radio", "uhf/radio", "hf/tuner", "hf/ant-switch", "hf/switch"]
  },
  "expose": {
    "device": { "name": "Shelly Plug S", "model": "Shelly Plug S", "manufacturer": "Shelly" },
    "fields": [
      {
        "key": "power", "name": "Power", "type": "enum", "options": ["on", "off"],
        "writable": true,
        "command": { "action": "set_power", "value_key": "value", "value_type": "string" }
      }
    ]
  }
}
```

- `role` is `power` (model §4).
- `capabilities.fail_safe` is the Shelly power-on default (`off` ⇒ a mains blip
  drops the station; the plug restores OFF). Config default `off`; all three
  plugs are configured `on` (they come back as they were / on).
- `capabilities.feeds` lists the downstream slot addresses this supply powers.
  Set for all three slots (`psu-13v8`: the DC loads above; `antennas`:
  `hf/ant-ctrl`, `hf/rotator`, `uhf/az-rotator`, `uhf/el-rotator`;
  `shack-pc-mains`: `power/shack-pc`, `uhf/sat-track`). Omitted from `/meta`
  entirely when empty.
- `expose` is the consumer-neutral field surface (model §3.1, Appendix C);
  `hadiscovery` renders HA discovery from it (model §9). `power` is the single
  writable field; its `command` rides the argument under the conventional
  `value` key (stationa /cmd convention).

---

## 4. `/state` — live state snapshot

Retained. Published on change (deduped against the last snapshot; not republished
for unchanged telemetry). Not published while the bridge client is disconnected
(the LWT already covers liveness).

```json
{
  "ts": "2026-07-14T18:42:01Z",
  "power": "on",
  "device_online": true,
  "apower": 84
}
```

When the Shelly goes away (its last will `<id>/online` = `false`):

```json
{
  "ts": "2026-07-14T18:43:02Z",
  "power": "on",
  "device_online": false,
  "error": "shelly online=false"
}
```

| Field | Type | Meaning |
|-------|------|---------|
| `ts` | string (RFC3339) | snapshot timestamp (UTC) |
| `power` | `on` \| `off` | the **actual** relay position, read back from the Shelly's native announce (not the last command) |
| `device_online` | bool | Shelly reachability: follows `<id>/online` (`true` on connect, `false` = its last will); a status announce also sets it true |
| `error` | string, omitempty | reason the device was marked offline |
| `apower` | number (W), omitempty | active power draw, rounded to whole watts (since 2026-12-21). Gen2+ plugs only (from `apower` in the status announce); absent for a Gen1 plug, before the first reading and while `device_online` is `false`. `0` is a real reading. A change of the rounded value republishes `/state`. powerseq reads it on `shack-pc-mains` (`wait-pc-power-off`) |

`power` reflects the **actual** relay position, confirmed by the Shelly's own
native status announce — never an open-loop assumption from the last `/cmd`.

---

## 5. `/status` — liveness

Retained. Driven by the MQTT LWT: `online` while the slot's paho client is
connected, `offline` when the process dies (or the will fires). This is liveness
of the **bridge**, not the Shelly — the Shelly's reachability is `device_online`
in `/state`.

---

## 6. `/cmd` — command

Retained. Accepted payload (the argument rides under `value`):

```json
{ "action": "set_power", "value": "on" }
{ "action": "set_power", "value": "off" }
```

`set_power` drives the Shelly relay (switch 0) over the Gen2+ RPC-over-MQTT
topic `<shelly_id>/rpc`:

```json
{ "id": 1, "src": "shelly-power-bridge", "method": "Switch.Set", "params": { "id": 0, "on": true } }
```

The Shelly's response (on `<shelly_id>/rpc/rb`) is not consumed — the resulting
native status announce is the confirmation (fire-and-observe, model §8).
Unknown actions or values are logged and dropped.

### 6.1 Outside changes update the retained `/cmd`

The relay can also move outside the bus: the plug button, the Shelly app, or
Home Assistant talking to the plug directly. The bridge then adopts the new
position as the intent and publishes it as the retained `/cmd`, for example
`{ "action": "set_power", "value": "on" }`. A later replay then sets the relay
to the position the operator chose. Before this rule, a stale retained `off`
switched the PSU and the PC mains off when the bridge was redeployed
(2027-01-02).

The bridge notes a change as pending only when all of these apply:

- The Shelly is online, and the change goes from one known position to the
  other. The first reading after a start or after an outage is not a change.
- The bridge sent no command that moved the relay in the last 10 s. This
  excludes the announces of its own commands. A command that does not move the
  relay (for example the echo of the bridge's own rewrite) opens no window.
- The Shelly did not reconnect in the last 30 s. After a reboot the first
  status carries the power-on default, which the re-applied intent corrects.
- The bridge's own MQTT client did not connect in the last 30 s. After a
  reconnect, queued announces and the replay of the old `/cmd` arrive in
  either order.
- The new position differs from the intent, and the bridge's MQTT client is up.

The bridge adopts a pending change after 5 s. A Shelly reconnect, a Shelly
outage, a bridge reconnect, a command from the bus or a change back cancels it
first. The delay covers a Shelly that announces its status before its
`online=true` after a reboot. If the publish of the retained `/cmd` fails, the
bridge tries again after 30 s. The delay keeps a stalled broker from blocking
the jobs worker on every tick. While the relay is not in the adopted
position, the bridge holds the rewrite back. This covers a second press, and a
Shelly reboot before the re-apply lands. A confirmed newer change replaces the
rewrite. Otherwise the rewrite goes out when the relay is back.

The bridge receives its own rewrite back on `/cmd` (the echo). It does not
send the echo to the Shelly, because the echo would undo a second press made
since the adoption. The bridge counts the copies of each value that can still
come back. A publish that timed out counts too, because paho keeps the QoS 1
message and can send it after a reconnect. If such a late copy differs from
the current intent, the bridge publishes the intent again, because the late
copy replaced the retained value. The bridge stops waiting once no rewrite is
outstanding, the client is connected, and 10 s passed since the last attempt
and since its own connect. After a publish that timed out, it waits 2 minutes.
A broker can store and echo such a publish late, even with no reconnect.

A live command with the same value as a pending or outstanding adoption
applies as usual, and the bridge still publishes the rewrite. The broker does
not retain a command sent without the retain flag (testui sends them so).

A rewrite can still be outstanding when the bridge reconnects, or published
but not yet stored by the broker. The broker then replays the old retained
`/cmd` with the retain flag set. If that replay differs from the adopted
position, and the intent is still that position, the bridge keeps the relay
and publishes the rewrite. A live
command (retain flag clear) always wins.

A newer retained command from another client, published while the bridge was
disconnected, also arrives with the retain flag set. The bridge cannot tell it
from the old value. In that case the bridge keeps the relay, and its rewrite
replaces the other client's command on the broker. The other command is lost.

If the relay stays away from the intent for 2 minutes outside these windows
(also with a rewrite held back),
the bridge logs one warning: "relay is ... but the intent (retained /cmd) is
...". It does not adopt that state, because a lost re-apply after a reboot
looks the same. The next replay of `/cmd` would switch the relay.

Known limits:

- If the relay moves while the bridge is stopped or disconnected from the
  broker, the retained `/cmd` stays old. The bridge applies it at the next
  start or reconnect. Before you restart the bridge, compare each retained
  `/cmd` with `/state.power`.
- A button press made while the Shelly itself is offline is undone by the
  re-apply when it reconnects, as before this rule. This also applies to a
  press in the 5 s before the Shelly goes offline.
- While the bridge waits for echoes (up to 2 minutes after a publish that
  timed out), a live `/cmd` from another client with the same value counts as
  an echo. If the intent moved on since, the bridge publishes the intent again. If the operator
  pressed the button in that time, the press wins over that command.
- If another writer publishes a `/cmd` in the same few milliseconds as the
  bridge's rewrite, the rewrite can win.
- A live command sent without the retain flag (testui sends them so) moves
  the relay but leaves the old retained `/cmd` on the broker. The next replay
  switches the relay back. This is older than this rule. powerseq and
  hf_console publish retained.
- A Gen1 `overpower` trip reads as `off` and is adopted, so a replay does not
  switch a tripped load on again.

---

## 7. Shelly native topics (subscribed)

The bridge subscribes to the Shelly's native topics (the Shelly is also a
client on the same broker). `<shelly_id>` is the Gen2 device id / MQTT prefix
from the `[[slot]]` config.

| Topic | Direction | Payload | Used for |
|-------|-----------|---------|----------|
| `<shelly_id>/status/switch:0` | Shelly → bridge | `{"output":true,"apower":…,"aenergy":{"total":…}}` | canonical `power` + `apower` + `device_online=true` (needs "Generic status update over MQTT" on the plug) |
| `<shelly_id>/online` | Shelly → broker | `true` / `false` | `device_online` only — never `power`; retained `true` on connect, `false` is the Shelly's last will |
| `<shelly_id>/rpc` | bridge → Shelly | `Switch.Set` RPC | drive relay 0 on `set_power` |

Gen1 slots (`generation = "gen1"`, e.g. the Plug S "TrxPsu") use the Gen1 protocol
instead; `<shelly_id>` is the Gen1 MQTT id (`shellyplug-s-A71704`):

| Topic | Direction | Payload | Used for |
|-------|-----------|---------|----------|
| `shellies/<shelly_id>/relay/0` | Shelly → bridge | `on` \| `off` \| `overpower` (= off) | canonical `power` + `device_online=true` |
| `shellies/<shelly_id>/online` | Shelly → broker | `true` / `false` | `device_online` only (same semantics as Gen2+) |
| `shellies/<shelly_id>/relay/0/command` | bridge → Shelly | `on` \| `off` | drive relay 0 on `set_power` |

On a Gen1 device, enabling MQTT disables its Shelly Cloud connection (firmware
limitation); local HTTP/CoIoT (Home Assistant's Shelly integration) keeps working.

A status announce sets `device_online=true` and updates `power`. `<id>/online`
sets `device_online` only. The Shelly does not repeat `true`, so silence is not an
outage. The watcher (10 s tick) marks the device offline when its last word was
`false`, or when it was never heard within 75 s of bridge start ("shelly never
heard"), publishing a `/state` snapshot with `device_online=false` and an `error`.
The plug must publish to the same broker as the bridge.
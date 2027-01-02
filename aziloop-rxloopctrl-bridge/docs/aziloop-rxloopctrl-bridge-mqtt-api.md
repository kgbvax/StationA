# MQTT schema — aziloop-rxloopctrl-bridge

This page is the wire contract of the slot `muehle/hf/rx-loop-ctrl` (role `rx-loop-ctrl`).
The slot is part of the station integration model
(`../../docs/station-integration-model.md` §7.1).

## 1. Topics

`<site>/<station>/<slot>/{meta,state,status,cmd}`, by default `muehle/hf/rx-loop-ctrl`.

| Suffix | Retained | Purpose |
|--------|----------|---------|
| `/meta` | yes | birth certificate, sent on each connect |
| `/state` | yes | JSON snapshot, sent on each change |
| `/status` | yes | `online` or `offline` of the bridge (Last Will) |
| `/cmd` | no | one-shot intent, a retained replay is dropped |

## 2. `/state`

```json
{ "ts": "2027-01-01T18:30:00Z", "az": 235, "pattern": "cardioid", "power": true,
  "preamp": true, "atten_db": 6, "isolated": false,
  "rx_input": "rx_a", "rx_input_main": "ant1", "device_online": true }
```

| Field | Meaning |
|-------|---------|
| `az` | heading in degrees, 0 to 355 in steps of 5 |
| `pattern` | `cardioid` (K9AY mode, one direction) or `bidirectional` (Loop mode, `az` and `az` + 180°) |
| `power` | the loop unit at the antenna has power |
| `preamp` | the preamp of the loop unit is on |
| `atten_db` | attenuator of the control box: 0, 6, 12 or 18 |
| `isolated` | the attenuator disconnects the receiver, and `atten_db` is then 0 without a meaning |
| `rx_input` | radio input with the loop, as `select_rx` of `hf/radio` names it |
| `rx_input_main` | radio input with the transmit antenna |
| `device_online`, `error` | the AziLoop answers. While it is false, the other values are old |

The state is a read-back of the device. A change in the AziLoop app shows after at most the
poll interval (2 s).

## 3. `/cmd`

Each value is in `value`.

| Action | Value | AziLoop frame |
|--------|-------|---------------|
| `set_az` | number 0 to 360, rounded to 5 | `{SET,K9AY,1,nnn}` or `{SET,LOOP,1,nnn}`, the pattern stays |
| `set_pattern` | `cardioid` or `bidirectional` | the same frames, the heading stays |
| `set_preamp` | bool | `{SET,PRMP,1,TRU}` or `{SET,PRMP,1,OFF}` |
| `set_attenuator` | 0, 6, 12 or 18 | `{SET,ATTN,1,nnn}` |
| `set_power` | bool | `{SET,POWR,1,TRU}` or `{SET,POWR,1,OFF}` |

If the loop unit has no power, each command except `set_power` first sends
`{SET,POWR,1,TRU}`. The bridge logs and drops an unknown action, a bad value and a command
while the AziLoop does not answer.

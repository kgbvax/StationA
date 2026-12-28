# mqtt-broker — station Mosquitto on scmino, bridged to the Home Assistant broker

This is the **station MQTT broker**: a Mosquitto instance on
[scmino](../CLAUDE.md) (`scmino`; originally planned for shari) that the
station components connect to, with a mosquitto `bridge` connection
replicating the `muehle/#` namespace to the Home Assistant broker at
`192.168.1.50:1883` (HA's own Mosquitto add-on).

**Why.** The HA broker is in the house, not the shack. Station components that used it
would reach it over the house LAN, so if the shack↔house link drops the
station loses its entire bus — `antennaselect`, `powerseq`, and the `hf_console`
tablet can no longer coordinate even though all the radios/PAs/rotators are
physically fine and locally reachable. The shack-local broker gives the station a
working bus independent of the house link; HA is a consumer that catches up
when the link returns.

This is **not a Go component** (no `go.mod`, not in `go.work`) — it is plain
config + a deploy script, like the ESPHome/PlatformIO projects. **No station
component code changes were needed**: every component already configures a
single broker address, so each is simply pointed at the shack broker.

> **The mirror to the Home Assistant broker is off since 2026-12-28, at the operator's request.** Home Assistant gets no station data and
> sends no commands. The `connection bridge-to-ha` block in `/etc/mosquitto/mosquitto.conf` on scmino is
> commented out with `#OFF#`. To enable it again, remove that prefix and restart mosquitto. The broker
> `.50` also refused the login `hf` ("not authorised") on 2026-12-27, so correct that login first. The
> text below describes the setup with the mirror on. A new install from `mosquitto.conf.example` has the
> mirror on.

> **Current state.** The broker runs on **scmino** (`scmino:1883`; since
> 2026-10-01) and is the station broker: all station clients connect to it. It is
> bridged to `.50` as a `muehle/#` mirror in both directions, `homeassistant/status`
> in, `homeassistant/+/+/+/config` out (see `mqtt-broker/mosquitto.conf.example`).
> The bridge logs in to `.50` as `hf`; the only local account is `hf`. shari runs
> no broker. Never put a `bwbroker` alias in any `/etc/hosts` that points anywhere
> but the station broker (in the 2026-09-26 incident it resolved to `.50`). The
> topology and ACL sections below describe the split-mapping design the bridge
> may be narrowed to.

## Topology

```
   scmino                        HA box (192.168.1.50)
   ┌─────────────────────────────┐               ┌──────────────────┐
   │ Mosquitto (shack, primary)  │── bridge ───▶ │ Mosquitto (HA)   │
   │ 127.0.0.1:1883              │   connection  │ :1883  (untouched)│
   │  - muehle/# authoritative   │               │  - HA MQTT integ.│
   │  - homeassistant/# discovery│               │  - HA birth topic│
   └──────┬──────────────────────┘               └────────▲─────────┘
          │ 127.0.0.1                                      │
   ┌──────┴──────────────────────────────────────┐         │
   │ all station Go services (flexbridge, ultra,  │  HA UI reads state & sends cmd
   │ antennaselect, powerseq, hadiscovery, …)     │  via its MQTT integration on .50
   └─────────────────────────────────────────────┘
   Remote MQTT clients (Shelly plugs, M5 PLC, ant-switch ESP, console tablet, Dial,
   the shari services) connect to scmino:1883 over the shack LAN.
```

**Authority:** `muehle/#` is primary on the shack broker; HA is a consumer via
the bridge. `homeassistant/status` (HA birth) originates on `.50` and is
forwarded in. `hadiscovery` runs on scmino and renders discovery **out** to HA —
consistent with the integration-model invariant "HA is the reference consumer,
not a privileged one."

## The bridge (topic directions)

Lives in `mosquitto.conf.example` under the `connection bridge-to-ha` block.
Direction is split (no `both`) so message loops are structurally impossible;
`try_private true` (default) is an extra loop guard.

| `topic` directive                        | dir | why                                                                       |
|-----------------------------------------|-----|---------------------------------------------------------------------------|
| `topic muehle/+/+/state out 1`           | out | HA needs slot state (sensors) — retained                                  |
| `topic muehle/+/+/meta out 1`           | out | HA needs device/class metadata — retained                                 |
| `topic muehle/+/+/status out 1`         | out | HA `availability_topic` (LWT online/offline) — retained                    |
| `topic homeassistant/+/+/+/config out 1`| out | hadiscovery-rendered discovery objects → HA ingests                       |
| `topic homeassistant/status in 1`       | in  | HA birth triggers hadiscovery to re-publish discovery                     |
| `topic muehle/+/+/cmd in 1`              | in  | **required** — hadiscovery renders `command_topic=<addr>/cmd` for writable components; HA publishes cmds on `.50` |

The `homeassistant/status` `in` line is specific (no broader `homeassistant/#`
`in` exists), so there is no overlap with the `homeassistant/+/+/+/config`
`out` line. Local command origins (the console tablet) publish `cmd` on the
shack broker directly and are **not** bridged out — HA does not subscribe to
`/cmd`.

## Accounts and ACLs

Shack broker (`acl.conf.example`):

| user     | read                                                  | write                                                |
|----------|-------------------------------------------------------|------------------------------------------------------|
| `hf`     | `#` (full)                                            | `#` (full) — trusted station-internal account        |
| `bridge` | `muehle/+/+/state`, `/meta`, `/status`, `homeassistant/+/+/+/config` | `homeassistant/status`, `muehle/+/+/cmd`, `local/bridge-to-ha` |
| `console`| `muehle/+/+/state`, `/meta`, `/status`                | `muehle/+/+/cmd` (narrow)                            |
| `dial`   | `muehle/hf/rotator/state`, `/status`                  | `muehle/hf/rotator/cmd` (one slot only)              |

- **`hf`** is the shared account all station Go services (via `127.0.0.1`) and
  the **Shelly smart plugs** connect as. The Shelly plugs publish on their own
  Gen2+ prefix (e.g. `shellyplugsg3-<id>/...`), not under `muehle/#`; because that
  prefix is per-device and varies by model, `hf` gets full `readwrite #` rather
  than a narrow pattern. Narrow it to `muehle/#` + concrete Shelly prefixes if
  your model list is fixed. `hadiscovery` also runs as `hf` (needs to read
  `muehle/+/+/meta` + `homeassistant/status` and write `homeassistant/#`).
- **`bridge`** is the local side of the bridge connection — kept narrow so it
  can never originate station state or consume HA commands.
- **`console`** is the `hf_console` tablet (`hf_console/CLAUDE.md` already
  recommends a dedicated console user). Configure the tablet with this account,
  not `hf`.
- **`dial`** is the M5Stack Dial rotator control head
  (`m5dial-hf-rotctrl/` firmware) — the narrowest account on the broker: it
  touches exactly one slot (`muehle/hf/rotator`, read its state/status, write
  its cmd). Configure the Dial's `src/secrets.h` with this account, not `hf`.
  The broker deploy is seed-once, so on an already-deployed broker add this
  account by hand on scmino (`acl.conf` + `mosquitto_passwd`, then restart
  mosquitto).

HA broker (`.50`, configured in the HA Mosquitto add-on — **outside this
repo**): a `stationa-bridge` account with read `homeassistant/status` +
`muehle/+/+/cmd` and write `muehle/+/+/state|meta|status` +
`homeassistant/+/+/+/config`.

## Deploy

```bash
# From this directory — seeds config, ACL, and password db once on scmino.
HF_MQTT_PASSWORD=... BRIDGE_MQTT_PASSWORD=... CONSOLE_MQTT_PASSWORD=... DIAL_MQTT_PASSWORD=... ./deploy.sh
```

`deploy.sh` is seed-once (see `../docs/conventions/config-and-secrets.md`):
- installs `mosquitto`/`mosquitto-clients` via apt if missing;
- seeds `/etc/mosquitto/mosquitto.conf` (0600) and `acl.conf` only if absent;
- seeds the password db `/etc/mosquitto/passwd` (0600) with
  `hf`/`bridge`/`console`/`dial` from the `*_MQTT_PASSWORD` env vars, only if
  absent. The passwords travel in a 0600 seed file (scp), are hashed on scmino
  with `mosquitto_passwd -U` as the deploying user, and never appear on the ssh
  command line or in a `sudo` argv (so not in `ps` or the journal). A password
  with a line break is refused;
- enables + restarts the `mosquitto` systemd unit.

After the first deploy, edit on the device — **do not** redeploy to change
settings (it would no-op):

1. Set the bridge secret: in `/etc/mosquitto/mosquitto.conf`, under
   `connection bridge-to-ha`, uncomment `remote_password <value>` with the
   HA-side `stationa-bridge` account password. Restart mosquitto.
2. If any password was skipped (env var empty), add it on the device:
   `sudo mosquitto_passwd /etc/mosquitto/passwd hf` (repeat for `bridge`,
   `console`, `dial`).
3. To add the `dial` account to a broker deployed before it existed: append
   the `dial` user block from `acl.conf.example` to `/etc/mosquitto/acl.conf`,
   `sudo mosquitto_passwd /etc/mosquitto/passwd dial`, then
   `sudo systemctl restart mosquitto`.

### HA-side setup (outside the repo)

1. In the Home Assistant Mosquitto add-on config, add a `stationa-bridge` user
   with a password, and an ACL granting read `homeassistant/status` +
   `muehle/+/+/cmd` and write `muehle/+/+/state|meta|status` +
   `homeassistant/+/+/+/config`. Restart the add-on.
2. Confirm HA still publishes `homeassistant/status = online` on birth (it does
   by default). The bridge forwards this in to drive `hadiscovery`.
3. HA's MQTT integration keeps pointing at `.50` — no change there.

## Pointing station components at the broker

Every component points at this broker; this checklist is for new, replaced or re-flashed ones. There is **no code change** —
only broker addresses in config / defaults / docs. Defaults were updated across
the repo; on the devices, the seeded config files own the values, so edit them
in place where they diverge.

**Go services on scmino** → `tcp://127.0.0.1:1883` (broker is co-located):
`flexbridge`, `ultrabridge`, `acom1200s-pa-bridge`, `wrc-rotator-bridge`,
`tgxl-tuner-bridge`, `powerseq`, `antennaselect`, `antmode`, `beamsteer`,
`hadiscovery`, `working-station` (opsotter), `icom9700-radio-bridge`, … (the root
`CLAUDE.md` host list). `shelly-power-bridge` uses the broker
(`tcp://scmino:1883`). Edit `/etc/<service>/config.toml` `mqtt.broker` (or the matching
`*_MQTT_BROKER` env override) and the `*_MQTT_PASSWORD` to the shack broker's
`hf` password, then `sudo systemctl restart <service>`.

**Go services on shari** (`spid-ercm-rotator-bridge`, `hf-mqtt-capture`) →
`tcp://scmino:1883` (same edit as above).

**Remote MQTT clients** → `scmino:1883` (the scmino LAN address):
- **Shelly plugs** — reconfigure each device's MQTT settings to the scmino
  broker, `hf` user. (Device-side, via the Shelly web UI; not in this repo.)
  Done 2026-10-18 with shelly-power-bridge.
- **M5 PLC** (`m5stamp-hf-ctrl`) — set `MQTT_HOST` in `secrets.h` and reflash.
  Done 2026-10-03 (PLC #1).
- **ant-switch ESP** (`waveshare_relay-antswitch-bridge`) — set `mqtt_broker` in
  the ESPHome YAML / `secrets.yaml` and reflash.
- **`hf_console` tablet** — set the broker to `scmino:1883` on first
  launch or via the console top-bar gear. Use the `console` account.
- **M5Stack Dial rotator head** (`m5dial-hf-rotctrl`) — set `MQTT_HOST` in
  `src/secrets.h` to `scmino` and reflash. Use the `dial` account.

## Operational behavior

- **Shack↔house link down:** the station keeps its
  full local bus on scmino (Go services via `127.0.0.1`, remote devices via the
  scmino IP); `antennaselect`,
  `powerseq`, and the console keep working. HA goes stale and **cannot command
  the station** until the link returns — this is the intended trade-off (shack
  autonomy). On link restore, retained `state`/`meta`/`status` re-sync to HA; an
  HA birth (if HA rebooted) re-triggers discovery.
- **scmino reboot:** `mosquitto` is a systemd service with persistence, so
  retained `meta`/`state` survive and the bus re-seeds on boot before the
  bridges reconnect.
- **HA reboot:** HA republishes `homeassistant/status=online` → the bridge
  forwards it in → `hadiscovery` republishes discovery out → HA ingests. This
  is the standard HA-rebirth flow, unchanged from the single-broker setup.
- **Cold start, HA down:** `hadiscovery` publishes nothing until an HA birth
  arrives over the bridge.

## Verification

1. **Broker up:** `systemctl status mosquitto` and
   `mosquitto_sub -h 127.0.0.1 -t '$SYS/#' -v`.
2. **Bridge both directions + retain:** publish a retained
   `muehle/test/foo/state` on `127.0.0.1`, subscribe to it on `.50` → arrives.
   Publish `muehle/test/foo/cmd` on `.50`, subscribe on `127.0.0.1` → arrives.
3. **Canary service:** when pointing a service at the broker, start with a
   lightweight one (e.g. `antennaselect`) at `127.0.0.1`, restart, confirm its
   `muehle/.../meta` + `/state` appear on `.50` (bridged) and the HA entity
   shows up.
4. **hadiscovery:** with HA up, restart `hadiscovery` → on HA birth it
   republishes discovery; confirm HA entities appear. Toggle a writable HA
   entity → confirm the `cmd` arrives at the shack broker
   (`mosquitto_sub -h 127.0.0.1 -t 'muehle/+/+/cmd'`).
5. **Outage drill:** firewall-block `.50` from scmino; confirm the station still
   responds to console commands and `antennaselect` still reconciles locally.
   Unblock → confirm re-sync.
6. **Remote devices:** reconfigure each Shelly plug, the M5 PLC, the ant-switch
   ESP, and the tablet; confirm each appears on the shack broker
   (`mosquitto_sub -h 127.0.0.1 -t 'muehle/#' -v`).

## Out of scope

- No TLS (the whole stack is plain `tcp://…:1883` on the LAN). If the
  house↔shack link ever leaves the LAN, revisit TLS on the bridge connection.
- No change to HA's MQTT integration or to any station component's MQTT code.

## License

Copyright © 2026 Ingomar Otter.

Licensed under the GNU Affero General Public License v3.0 or later
(SPDX: `AGPL-3.0-or-later`) — see [LICENSE](LICENSE).

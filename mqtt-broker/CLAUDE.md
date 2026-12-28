# CLAUDE.md — mqtt-broker

> **The mirror to the Home Assistant broker is off since 2026-12-28, at the operator's request.** Home Assistant gets no station data and
> sends no commands. The `connection bridge-to-ha` block in `/etc/mosquitto/mosquitto.conf` on scmino is
> commented out with `#OFF#`. To enable it again, remove that prefix and restart mosquitto. The broker
> `.50` also refused the login `hf` ("not authorised") on 2026-12-27, so correct that login first. The
> text below describes the setup with the mirror on. A new install from `mosquitto.conf.example` has the
> mirror on.

The **station Mosquitto broker**, running on **scmino** (`scmino`,
since 2026-10-01; originally planned for shari) and bridged to the Home
Assistant broker at `192.168.1.50:1883`.

**Current state: this is the station broker.** All station clients connect to
`scmino:1883`, including M5 Stamp PLC #1 (`m5stamp-hf-ctrl`, `hf/switch`;
`MQTT_HOST` in its gitignored `src/secrets.h`), shelly-power-bridge
(`power/*`) and the Shelly plugs it fronts. A Shelly's native topics
(`<shelly_id>/…`) are NOT under `muehle/#`, so a plug must use the same broker as
the bridge. The bridge to the HA broker `.50` mirrors `muehle/#` both ways (login
`hf` on `.50`), so Home Assistant sees the bus; it may later be narrowed to the split
mapping in `mosquitto.conf.example`. Local accounts: `hf` only
(`deploy.sh` skips an account without a password; `bridge`/`console`/`dial` from
`acl.conf.example` are not seeded on scmino).
Never add a `bwbroker` hosts alias that points anywhere but the station broker (in
the 2026-09-26 incident it resolved to `.50`). The broker exists so the station keeps
a working `muehle/#` bus even when the shack↔house link is down; HA is a consumer that
catches up when the link returns.

This is **not a Go component** — no `go.mod`, not in `go.work`. It is plain
config + a deploy script, like the ESPHome/PlatformIO projects:

| File | Purpose |
|------|---------|
| `mosquitto.conf.example` | listener, persistence, password/acl files, the `connection bridge-to-ha` block with split topic directions |
| `acl.conf.example` | `hf` / `bridge` / `console` / `dial` user ACLs |
| `deploy.sh` | seed-once install to scmino (apt, config, password db, systemd); passwords go in a 0600 seed file hashed with `mosquitto_passwd -U`, never on a command line |
| `deploy_test.sh` | offline test of `deploy.sh` with fake ssh/scp: no password on the ssh command line or in the remote script, seed content, `-U` hashing |
| `README.md` | full topology, topic-direction table, ACLs, HA-side setup, operational behavior, verification |

Read [`README.md`](README.md) first — it is the reference. The full broker
topology is also documented in
[`../docs/conventions/mqtt-topology.md`](../docs/conventions/mqtt-topology.md).

## Deploy

```bash
HF_MQTT_PASSWORD=... BRIDGE_MQTT_PASSWORD=... CONSOLE_MQTT_PASSWORD=... DIAL_MQTT_PASSWORD=... ./deploy.sh
```

Then set `remote_password` under `connection bridge-to-ha` in
`/etc/mosquitto/mosquitto.conf` on scmino and `sudo systemctl restart mosquitto`.
(The 2026-10-01 deploy ran with `HA_REMOTE_USER=hf` and no password env vars;
the `hf` password was then seeded on scmino from the local vhfcam-restream
config into `passwd` (via `mosquitto_passwd -U`) and `remote_password`.)
See README.md "HA-side setup" for the matching `stationa-bridge` account on the
HA Mosquitto add-on.

## Conventions

Config/secrets follow [`../docs/conventions/config-and-secrets.md`](../docs/conventions/config-and-secrets.md):
0600 files, seed-once, secrets never in the repo. Deployment follows
[`../docs/conventions/deployment.md`](../docs/conventions/deployment.md). The
`mosquitto` unit from apt is already hardened by upstream; the broker needs
outbound TCP to `.50:1883` (the bridge) and inbound `1883` on the shack LAN.
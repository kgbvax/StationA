# CLAUDE.md — autopush

Push relay logic slot `muehle/hf/autopush` (unit `autopush`, runs on scmino). It reads the 75auto slot `muehle/hf/auto-op` and drives the Live Activity of hf_console on the iPhone through APNs. iOS closes the broker link of the app in the background, so the card can only follow the session through push.

The card is view-only: the relay never sends a command to 75auto and never holds the 75auto command key.

API (authoritative): `docs/autopush-mqtt-api.md`. 75auto contract: the `auto-op` API in the 75auto repository (`docs/interfaces/auto-op-mqtt-api.md`).

## Layout

| Path | What |
|---|---|
| `internal/summary` | Pure: `/state` to card content, freshness, lifecycle (start, update, end, renewal, pacing). Fake-clock tests. |
| `internal/apns` | ES256 JWT, HTTP/2 client, payloads, reply mapping. |
| `internal/tokens` | HTTP token endpoint for the phone and the token store. |
| `internal/engine` | Runtime: wires messages, lifecycle, store, and APNs. Single-threaded on the jobs worker. |
| `internal/store` | Atomic JSON state file. |
| `internal/mqtt` | Paho wiring. Every input is `Enqueue`d; no handler publishes. Clean session. |
| `internal/config` | TOML config (`config.example.toml`; unknown keys are an error). |

## Rules

- **Judge 75auto by what arrives, never by the clock of bwpc.** A retained `/state` is fresh only after a `/beat` or a new `seq`.
- **One start per card.** iOS allows only a few starts by push. A start is sent again only when APNs did not answer 200.
- **The APNs key never leaves scmino.** `deploy.sh` does not copy it. It is a 0600 file owned by the service user.
- **The token endpoint answers only `http.allowed_sources`.** Not systemd `IPAddressAllow`: that filters all traffic of the unit and blocks APNs.

## Build / test / deploy

```bash
go test -race ./...
APNS_KEY_ID=<10 chars> ./deploy.sh   # first deploy (seed-once /etc/autopush/config.toml); host scmino; unit "autopush"
```

The slot is listed in the station landing-page inventory (`stationportal/internal/inventory/inventory.toml`) and in the hf_console host map and wiring (`hf_console/lib/store/station_hosts.dart`, `wiring.dart`). Keep them in step if the host or unit changes.

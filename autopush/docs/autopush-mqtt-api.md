# MQTT and HTTP interface — autopush

This document describes the interface of **autopush** (the Live Activity push relay). autopush implements the `hf/autopush` slot of the station integration model (`../../docs/station-integration-model.md`), role `push-relay`, link `none`.

It is the authoritative contract, derived from `internal/mqtt/client.go`, `internal/engine/engine.go`, `internal/tokens/handler.go`, `internal/summary`, and `internal/apns/payload.go`.

autopush reads the 75auto slot `muehle/hf/auto-op` and drives the Live Activity of hf_console on the iPhone through APNs. iOS closes the broker link of the app in the background, so the card on the lock screen can follow the session only through push. The card is view-only. autopush sends no command to 75auto and has no `/cmd`.

---

## 1. Connection

| Property | Value |
|----------|-------|
| Protocol | MQTT 3.1.1, plain TCP (`tcp://192.168.1.178:1883` on scmino) |
| Authentication | Username and password from `[mqtt]` (account `hf`) |
| Clean session | **Yes**. The inputs are a retained `/status`, a retained `/state`, and the live `/beat`. Nothing queued while the relay was away is worth replaying. |
| Auto-reconnect | Yes. The first connect retries until the broker accepts. |
| Client ID | `muehle-hf-autopush` (configurable with `mqtt.client_id`) |

---

## 2. Topics

| Topic | Retained | Direction | Purpose |
|-------|----------|-----------|---------|
| `muehle/hf/autopush/meta` | yes | autopush → bus | birth certificate |
| `muehle/hf/autopush/state` | yes | autopush → bus | the card and the token counts |
| `muehle/hf/autopush/status` | yes | broker LWT | `online` / `offline` |
| `muehle/hf/auto-op/status` | yes | 75auto → autopush | 75auto liveness |
| `muehle/hf/auto-op/state` | yes | 75auto → autopush | the view of the session |
| `muehle/hf/auto-op/beat` | no | 75auto → autopush | heartbeat |

---

## 3. `/status`

Plain string, retained, QoS 1: `online` on every connect, `offline` as the Last Will and on a clean stop.

---

## 4. `/meta`

Retained JSON, published on every connect. No `expose` block, so hadiscovery makes no HA device.

```json
{
  "schema": "1.0",
  "role": "push-relay",
  "link": "none",
  "location": "bauwagen",
  "host": "scmino",
  "capabilities": {
    "reads": ["hf/auto-op"],
    "push": "apns-liveactivity",
    "environment": "sandbox",
    "push_ready": true
  }
}
```

`push_ready` is false when no APNs key is configured. The relay then keeps the tokens and the card state but sends no push.

---

## 5. `/state`

Retained JSON, QoS 1, published on a change and on every connect.

```json
{
  "ts": "2026-12-12T18:00:00Z",
  "card": "active",
  "card_started_ms": 1797082396865,
  "last_start_ms": 1797082396865,
  "devices": 1,
  "start_tokens": 1,
  "update_tokens": 1,
  "environment": "sandbox",
  "push_ready": true,
  "last_error": "",
  "last_error_ms": 0
}
```

| Field | Type | Notes |
|-------|------|-------|
| `ts` | string | RFC 3339 UTC time of the snapshot. A change of `ts` alone does not cause a publish. |
| `card` | string | `none`, `active`, or `offline` (a card on record while 75auto is offline or not fresh) |
| `card_started_ms` | int | Unix ms of the first start push of the card, 0 without a card |
| `last_start_ms` | int | Unix ms of the last start the relay tried. Compare it with the phone when a card did not appear: iOS allows only a few starts by push. |
| `devices`, `start_tokens`, `update_tokens` | int | Counts of the token store |
| `environment` | string | `sandbox` or `production` (`apns.environment`) |
| `push_ready` | bool | An APNs key is configured |
| `last_error`, `last_error_ms` | string, int | The last APNs reason or transport error and its time, empty and 0 when none |

---

## 6. How the relay reads 75auto

- A retained `/state` that arrives at a subscribe can be old. The data is fresh only after a `/beat`, or a `/state` with a new `seq`. The relay uses its own receive time, never `ts` or `now_ms`, because the clock of bwpc is not reliable.
- `/status` `offline` means offline at once. With a card active, 10 s without a fresh message also means offline (75auto beats every 2 s in a session).
- A card starts on a fresh view with `session.source` `live` and `session.state` `connecting` or `running`, when no card is on record. A replay never starts a card.
- A fresh view whose session is no longer open ends the card. The card stays 15 minutes on the lock screen.
- A card of age 7 h 30 min ends. While the session runs, a new card starts in its place (iOS ends a card after 8 h).

---

## 7. The card (APNs)

Push type `liveactivity`, topic `codeberg.kgbvax.hfConsole.push-type.liveactivity`, hosts `api.push.apple.com` (production) or `api.sandbox.push.apple.com` (sandbox). Token-based auth: an ES256 JWT from the .p8 key, reused for 45 minutes.

`attributes-type` is `AutoOpAttributes`, `attributes` is `{"station": "<de_call>"}`. The `content-state` has plain numbers and strings, and times are Unix seconds:

| Key | Type | Notes |
|-----|------|-------|
| `state` | string | `connecting`, `running`, `stopped` (latched stop), `ended` |
| `mode` | string | `observe`, `confirm`, `auto` |
| `band` | string | for example `20m` |
| `dx_call` | string | at most 20 bytes |
| `stage` | string | `CALL`, `RPT`, `R+RPT`, `RR73`, `LOG`, `NEXT`, or empty |
| `busy_pct` | int | occupied percent of the next periods, -1 when unknown |
| `presence_end` | int | Unix s, 0 outside auto mode. The phone counts down on its own. |
| `pending_call` | string | the call of a proposal that waits for Approve or Reject |
| `stop_reason` | string | at most 160 bytes |
| `offline_since` | int | Unix s of the last fresh message, 0 while online |
| `updated` | int | Unix s of the push |

Pacing: an ordinary change goes at priority 5, at least 10 s after the last push. A new proposal, a latched stop, and offline go at once at priority 10. A change of only `busy_pct` goes at most once a minute. A card gets an update at least every 2 minutes. Each start and update carries a `stale-date` 5 minutes ahead.

One start per card: a start is sent again, with a backoff of 30 s up to 5 min, only when APNs did not answer 200. An APNs 410 or `BadDeviceToken` drops the token.

---

## 8. Token endpoint (HTTP)

The phone gives its tokens over HTTP, not over MQTT, so the tokens never reach the `muehle/#` mirror to the HA broker, and iOS can deliver a new token while MQTT is down.

`http.listen` (default `:8097`). The endpoint answers only the source ranges of `http.allowed_sources` (default: the LAN, the tailnet, loopback). Any other source gets 403 before the body is read.

`POST /tokens`, JSON, at most 16 KiB, unknown fields refused:

```json
{
  "device_id": "hf-console-1a2b3c",
  "environment": "sandbox",
  "push_to_start_token": "<hex>",
  "update_tokens": ["<hex>"]
}
```

| Answer | When |
|--------|------|
| 204 | stored; the upload replaces the earlier tokens of the device |
| 400 | bad JSON, bad `device_id`, a token that is not lowercase hex of even length 32 to 512, more than 8 update tokens, a duplicate token, or an `environment` other than the relay's |
| 403 | the source is not in `http.allowed_sources` |

`update_tokens` are the tokens of the cards that are active on the device. The relay keeps at most 8 devices and drops the device with the oldest upload. Token values are never logged.

`GET /health` answers `{"ok":true}`.

---

## 9. Secrets and files

- The APNs key (.p8) is a 0600 file owned by the service user, `apns.key_file` (deploy default `/etc/autopush/apns.p8`). `deploy.sh` never copies it, and it is never in the repository.
- `/var/lib/autopush/state.json` (0600) holds the card record and the tokens. A relay restart continues the card and sends no second start.

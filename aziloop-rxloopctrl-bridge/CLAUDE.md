# CLAUDE.md — aziloop-rxloopctrl-bridge

The bridge connects a QuietRadio AziLoop DF-72 to MQTT (slot `muehle/hf/rx-loop-ctrl`,
role `rx-loop-ctrl`). The DF-72 is a receive-only antenna: two fixed crossed loops with an
electronic heading in steps of 5°. The first consumer is logotter (opsotter repository).

## Commands

```bash
go build ./cmd/aziloop-rxloopctrl-bridge
go test ./... -race            # no network and no hardware necessary (fake UDP device)
go vet ./... && gofmt -s -w .
./deploy.sh                    # only when the operator asks
```

`-debug` logs each frame of the AziLoop API.

## Architecture

AziLoop API (UDP) → `internal/aziloop` → `internal/bridge` → MQTT.

- `internal/aziloop`: `protocol.go` has the frames, and `device.go` has the requests. Only
  one request is on the wire at a time. A request without an answer goes out again, at most
  3 times. Every command sets an absolute value, so a second copy does no harm.
- `internal/bridge`: `/meta`, the retained `/state` (only changes) and `/cmd`.
- `cmd/…/main.go`: MQTT with Last Will, a bounded `/cmd` queue and the reconnect loop.

The bridge reads `{GET,STAT}` every 2 seconds and after each command. So a change in the
AziLoop app shows on the bus too.

## The AziLoop API

Sources: QuietRadio "Azi-News Issue 6: Aziloop API RFC", Rev 0.6, 2026-09-30,
<https://www.quietradio.co.uk/users/azi_news.pdf>, and "Aziloop API Beta test",
2026-11-16, which the operator has. Both have the same frames. The API is in a beta test,
and QuietRadio can change the format. Compare `protocol.go` with the final document.

- The commands and the answers go over a serial line (9600 baud, 8 data bits, no parity,
  1 stop bit). So an answer can come in more than one UDP datagram, and `askLocked` joins
  them.
- QuietRadio recommends 200 ms between two commands to the loop unit (`cmdGap`).
- Phase 1: the AziLoop app on Windows answers the API and controls the control box (CIU).
  The app must run on bwpc. The app version 1.6.0 of the user guide has no API.
- Phase 2: new CIU firmware answers the same frames without the app. Then change only
  `aziloop.address`. The CIU Server of today's firmware uses another protocol, and this
  bridge does not support it.
- The documents name no UDP port and no version of the app or the firmware with the API.
  The default `8022` is the port of the app's own client-server mode. Compare it with the
  app.
- The beta test document describes only the serial line and does not name UDP.
- The license of the app forbids reverse engineering. Use only the published API.

## Rules

- Receive only. The bridge never commands the radio and never transmits.
- The protection against the transmitter is hardware: the PTT line on "Mute in" of the
  control box. Never make software a part of it.
- A command while the AziLoop does not answer is dropped. Nothing is stored or sent later.
- A command to a loop unit without power turns the power on first. Only `set_power` false
  turns it off.

## Status

Not tested with a real AziLoop (2027-01-02). Not deployed.

Configuration: `config.example.toml`. The password is only in the EnvironmentFile
(`AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD`).

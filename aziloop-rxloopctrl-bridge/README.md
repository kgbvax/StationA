# aziloop-rxloopctrl-bridge

This bridge connects the receive antenna QuietRadio AziLoop DF-72 to MQTT (slot
`muehle/hf/rx-loop-ctrl`). It publishes the heading, the pattern, the preamp and the
attenuator of the loop. It runs the commands `set_az`, `set_pattern`, `set_preamp`,
`set_attenuator` and `set_power`. It never transmits.

Refer to `CLAUDE.md` for the architecture and to
`docs/aziloop-rxloopctrl-bridge-mqtt-api.md` for the wire contract. The configuration is in
`config.example.toml`, and `deploy.sh` installs the service.

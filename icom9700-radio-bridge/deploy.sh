#!/usr/bin/env bash
#
# Deploy icom9700-radio-bridge to a Raspberry Pi and install it as a systemd
# service.
#
# icom9700-radio-bridge is a network-only bridge: it talks to the IC-9700 over
# UDP (RS-BA1-style CI-V over LAN, control :50001 + CI-V data :50002 — no
# :50003 audio stream in v1) and to the MQTT broker over TCP. No serial
# device, no listeners, no local disk writes — so the unit needs no
# DeviceAllow, SupplementaryGroups, or udev rule, and can run under a strict
# sandbox.
#
# Usage:
#   ./deploy.sh                       # deploy to default host (scmino)
#   SSH_HOST=io@scmino ./deploy.sh
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino since 2026-10-18; address it by name, the IP changes with Tailscale)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: icom9700-radio-bridge)
#   SERVICE_USER    system user to run as (default: icom9700-radio-bridge)
#   INSTALL_DIR     remote install dir    (default: /opt/icom9700-radio-bridge)
#   BINARY          binary name           (default: icom9700-radio-bridge)
#
#   RADIO_HOST      radio_host value        (default: 9700.kgbvax.net)
#   LOCATION        location value          (default: bauwagen)  [published in /meta]
#   LOG_LEVEL       log.level value         (default: info)
#   MQTT_BROKER     mqtt.broker value       (default: tcp://192.168.1.178:1883)
#   MQTT_SITE       mqtt.site               (default: muehle)
#   MQTT_STATION    mqtt.station            (default: uhf)
#   MQTT_SLOT       mqtt.slot               (default: radio)
#   MQTT_USER       mqtt.user               (default: hf)
#   MQTT_PASSWORD   ICOM9700_MQTT_PASSWORD  (default: empty -> set on device)
#   CIV_USERNAME    [civ].username          (default: empty -> set on device)
#   CIV_PASSWORD    ICOM9700_CIV_PASSWORD   (default: empty -> set on device)
#   PARK_RIGCTLD_ADDR [park].rigctld_addr   (default: empty -> park_radio rejected; on scmino:
#                   "127.0.0.1:4532" — rigctld-ic9700 admits loopback only)
#   PARK_FREQ_HZ    [park].freq_hz          (required with PARK_RIGCTLD_ADDR)
#   PARK_MODE       [park].mode             (usb|lsb|cw|am|fm; required with PARK_RIGCTLD_ADDR)
#
# Configuration lives in a single 0600 TOML file on the target
# (/etc/icom9700-radio-bridge/config.toml). The two secrets are NOT in the
# TOML — the MQTT password and the CI-V login password are loaded from an
# EnvironmentFile (/etc/icom9700-radio-bridge/icom9700-radio-bridge.env,
# 0600) so they never appear in the unit file or process command line. Both
# files are SEEDED ONCE on first deploy from the variables above; subsequent
# deploys leave the on-device files untouched so the Pi owns its own settings.
# To change a setting after the first deploy, edit the file on the device (or
# delete it and redeploy to re-seed).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-icom9700-radio-bridge}"
SERVICE_USER="${SERVICE_USER:-icom9700-radio-bridge}"
INSTALL_DIR="${INSTALL_DIR:-/opt/icom9700-radio-bridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/icom9700-radio-bridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/icom9700-radio-bridge.env}"
BINARY="${BINARY:-icom9700-radio-bridge}"
PKG="./cmd/icom9700-radio-bridge"

RADIO_HOST="${RADIO_HOST:-9700.kgbvax.net}"
LOCATION="${LOCATION:-bauwagen}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-uhf}"
MQTT_SLOT="${MQTT_SLOT:-radio}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
CIV_USERNAME="${CIV_USERNAME:-}"
CIV_PASSWORD="${CIV_PASSWORD:-}"
PARK_RIGCTLD_ADDR="${PARK_RIGCTLD_ADDR:-}"
PARK_FREQ_HZ="${PARK_FREQ_HZ:-0}"
PARK_MODE="${PARK_MODE:-}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
# Written with umask 077 so the local temp copy is never world-readable.
# The secrets are deliberately NOT here — they live in the EnvironmentFile.
deploy_tmpfile SEED_CONFIG
# Seed the EnvironmentFile too (the two passwords). Separate temp so the
# secrets never ride alongside the non-secret TOML if someone inspects the
# transfer.
deploy_tmpfile SEED_ENV
{
  echo "# icom9700-radio-bridge configuration. Secrets are NOT here — the MQTT"
  echo "# and CI-V login passwords live in the EnvironmentFile"
  echo "# (icom9700-radio-bridge.env). Keep both files 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo "# The RS-BA1 protocol has no discovery — the radio address is required."
  echo "radio_host   = \"$(toml_escape "$RADIO_HOST")\""
  echo ""
  echo "[mqtt]"
  echo "# Station broker (Mosquitto on scmino)."
  echo "broker           = \"$(toml_escape "$MQTT_BROKER")\""
  echo '# client_id defaults to "<site>-<station>-<slot>" (model §8).'
  echo "site             = \"$(toml_escape "$MQTT_SITE")\""
  echo "station          = \"$(toml_escape "$MQTT_STATION")\""
  echo "slot             = \"$(toml_escape "$MQTT_SLOT")\""
  echo "location         = \"$(toml_escape "$LOCATION")\""
  echo "user             = \"$(toml_escape "$MQTT_USER")\""
  echo "# password is loaded from ICOM9700_MQTT_PASSWORD in the env file, never here."
  echo ""
  echo "[civ]"
  echo "# Radio SET > Network > Remote Control login (deploy gate 3; enabling"
  echo "# remote control restarts the radio)."
  echo "username = \"$(toml_escape "$CIV_USERNAME")\""
  echo "# civ password is loaded from ICOM9700_CIV_PASSWORD in the env file, never here."
  echo ""
  echo "[session]"
  echo "idle_timeout    = \"120s\""
  echo "max_attempts    = 3"
  echo "attempt_spacing = \"30s\""
  echo ""
  echo "[serial]"
  echo "# Read-only CI-V telemetry + the power_on wake — the ONLY serial path."
  echo "# device empty (default) = monitor_*/power_on cmds rejected. The deploy"
  echo "# host must be the Pi holding the radio's USB CI-V cable."
  echo "device         = \"\""
  echo "baud           = 115200"
  echo "meter_interval = \"500ms\""
  echo "power_on_frame = \"1a050201\""
  echo ""
  echo "[audio]"
  echo "# RX audio publisher: one \"host:port\" or an array of them, e.g."
  echo "# [\"192.168.1.178:45031\", \"192.168.1.178:45032\"] (vhfcam, bmrec)."
  echo "# Empty = no PCM is published."
  echo "publish_addr = \"\""
  echo "demand_ttl   = \"60s\""
  echo ""
  echo "[park]"
  echo "# park_radio retune (mode + frequency) via a rigctld on the CI-V host"
  echo "# (scmino) — never a serial port of this bridge. Empty = rejected."
  echo "rigctld_addr = \"$(toml_escape "$PARK_RIGCTLD_ADDR")\""
  echo "freq_hz      = ${PARK_FREQ_HZ}"
  echo "mode         = \"$(toml_escape "$PARK_MODE")\""
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
} > "$SEED_CONFIG"

{
  echo "# icom9700-radio-bridge EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the secrets."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "ICOM9700_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# ICOM9700_MQTT_PASSWORD=\"...\"   # set on the device (copy from another hf service config)"
  fi
  if [[ -n "$CIV_PASSWORD" ]]; then
    echo "ICOM9700_CIV_PASSWORD=\"$(toml_escape "$CIV_PASSWORD")\""
  else
    echo "# ICOM9700_CIV_PASSWORD=\"...\"    # set on the device (radio SET > Network login)"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=Icom IC-9700 UHF radio to MQTT bridge (icom9700-radio-bridge)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# All non-secret settings come from the config file; the MQTT and CI-V login
# passwords come from the EnvironmentFile. No secrets appear on the command
# line / in the unit.
ExecStart=${INSTALL_DIR}/${BINARY} -config ${CONFIG_FILE}
EnvironmentFile=${ENV_FILE}
Restart=on-failure
RestartSec=5
User=${SERVICE_USER}
Group=${SERVICE_USER}
# systemd owns /etc/icom9700-radio-bridge (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
# A writable state dir (unused today, reserved for future on-disk state).
StateDirectory=${SERVICE_NAME}

# Hardening. The bridge needs only outbound TCP (MQTT) and UDP (the radio's
# audio session) plus — when serial.device is configured — the radio's USB
# CI-V serial device (read-only telemetry + wake; allow-listed below). No
# listeners, no disk, no elevated capabilities, so the sandbox stays strict.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
DeviceAllow=char-ttyUSB rw
DeviceAllow=char-ttyACM rw
DeviceAllow=char-serial rw
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictAddressFamilies=AF_INET AF_INET6
RestrictNamespaces=true
LockPersonality=true
RestrictRealtime=true
RestrictSUIDSGID=true
RemoveIPC=true
CapabilityBoundingSet=
AmbientCapabilities=
ReadWritePaths=/var/lib/${SERVICE_NAME}
# Resource ceiling. shari is the single shared host running every station
# service; a leaky bridge with no limit could OOM the whole Pi and take the
# entire station down (spid template). The UDP retransmit buffers and every
# radio-silence-growable structure must stay bounded (plan R18).
MemoryMax=256M
StandardOutput=journal
StandardError=journal
SyslogIdentifier=${SERVICE_NAME}

[Install]
WantedBy=multi-user.target
EOF

# --- copy artifacts to the Pi ----------------------------------------------
echo ">> Copying files to ${SSH_TARGET}..."
deploy_scp "$DEPLOY_OUT" "${BINARY}.new"
deploy_scp "$UNIT_FILE" "${SERVICE_NAME}.service"
# Transfer the seed files to restrictive temp paths; the remote installs them
# only if neither exists yet, then removes the temp copies.
deploy_scp "$SEED_CONFIG" "${SERVICE_NAME}.config.seed"
deploy_scp "$SEED_ENV" "${SERVICE_NAME}.env.seed"

# --- install remotely -------------------------------------------------------
echo ">> Installing on ${SSH_TARGET}..."
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER CONFIG_DIR CONFIG_FILE ENV_FILE <<'REMOTE'
set -euo pipefail
SEED_CFG="/tmp/${SERVICE_NAME}.config.seed"
SEED_ENV="/tmp/${SERVICE_NAME}.env.seed"
# Always remove the transferred seeds (the config one carries no secret, but the
# env one does) when we're done.
trap 'rm -f "$SEED_CFG" "$SEED_ENV"' EXIT
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
# Seed the config ONCE: install only if the device has no config yet.
r_seed_once "$SEED_CFG" "$CONFIG_FILE" "$SERVICE_USER" config
# Seed the EnvironmentFile ONCE too (holds the two secrets).
r_seed_once "$SEED_ENV" "$ENV_FILE" "$SERVICE_USER" "env file"
if [ "$R_SEEDED" = 1 ]; then
  echo "   !! Set ICOM9700_MQTT_PASSWORD and ICOM9700_CIV_PASSWORD in"
  echo "   !! $ENV_FILE before relying on the bridge."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. icom9700-radio-bridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secrets: ${ENV_FILE}  (set ICOM9700_MQTT_PASSWORD + ICOM9700_CIV_PASSWORD if not seeded)"

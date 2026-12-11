#!/usr/bin/env bash
#
# Deploy wrc-rotator-bridge (the HF rotator bridge, binary `wrc-rotator-bridge`) to a
# Raspberry Pi and install it as a hardened systemd service.
#
# wrc-rotator-bridge bridges the HF antenna rotator (Yaesu G-450DC steered via an
# AF6SA WRC controller) to MQTT on the station three-plane topics
# (muehle/hf/rotator/{meta,state,status,cmd}). It dials the WRC over a
# WebSocket (default ws://192.168.1.108/wsrotor), subscribes to /cmd
# (set_az, stop, fwd, rev), and optionally runs a GS-232B TCP server on port
# 7373 for legacy rotator-control software. It is network-only — no serial
# devices — so the unit runs under the strictest sandbox (PrivateDevices=true)
# with only AF_INET/AF_INET6 for the outbound WS+MQTT and the inbound GS-232
# listen.
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@192.168.1.139 ./deploy.sh   # shari
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: wrc-rotator-bridge)
#   SERVICE_USER    system user to run as (default: wrc-rotator-bridge)
#   INSTALL_DIR     remote install dir    (default: /opt/wrc-rotator-bridge)
#   BINARY          binary name           (default: wrc-rotator-bridge)
#
#   ROTOR_URL       rotor.url value        (default: ws://192.168.1.108/wsrotor)
#   GS232_ENABLED   gs232.enabled          (default: true)
#   GS232_BIND      gs232.bind             (default: 0.0.0.0)
#   GS232_PORT      gs232.port             (default: 7373)
#   PSTROTATOR_ENABLED   pstrotator.enabled (default: true)
#   PSTROTATOR_BIND      pstrotator.bind    (default: 0.0.0.0)
#   PSTROTATOR_PORT      pstrotator.port    (default: 12040)
#   LOCATION        location value         (default: bauwagen)  [published in /meta]
#   HOST_NAME       host value             (default: scmino)     [published in /meta]
#   DEVICE_MODEL    device.model value     (default: Yaesu G-450DC)
#   DEVICE_LINK     device.link value      (default: ethernet)
#   LOG_LEVEL       log.level value        (default: info)
#   MQTT_BROKER     mqtt.broker value      (default: tcp://192.168.1.178:1883, the scmino station broker)
#   MQTT_SITE       mqtt.site              (default: muehle)
#   MQTT_STATION    mqtt.station           (default: hf)
#   MQTT_SLOT       mqtt.slot              (default: rotator)
#   MQTT_USER       mqtt.user              (default: hf)
#   MQTT_PASSWORD   WRC_ROTATOR_BRIDGE_MQTT_PASSWORD (default: empty -> set on device)
#
# Configuration lives in a 0600 TOML file on the target
# (/etc/wrc-rotator-bridge/config.toml); the MQTT password is NOT in the TOML — it is
# loaded from an EnvironmentFile (/etc/wrc-rotator-bridge/wrc-rotator-bridge.env, 0600)
# so it never appears in the unit file or process command line. Both files are
# SEEDED ONCE on first deploy from the variables above; subsequent deploys
# leave the on-device files untouched so the Pi owns its own settings. To
# change a setting after the first deploy, edit the file on the device (or
# delete it and redeploy to re-seed).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-wrc-rotator-bridge}"
SERVICE_USER="${SERVICE_USER:-wrc-rotator-bridge}"
INSTALL_DIR="${INSTALL_DIR:-/opt/wrc-rotator-bridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/wrc-rotator-bridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/wrc-rotator-bridge.env}"
BINARY="${BINARY:-wrc-rotator-bridge}"
PKG="./cmd/wrc-rotator-bridge"

ROTOR_URL="${ROTOR_URL:-ws://192.168.1.108/wsrotor}"
GS232_ENABLED="${GS232_ENABLED:-true}"
GS232_BIND="${GS232_BIND:-0.0.0.0}"
GS232_PORT="${GS232_PORT:-7373}"
PSTROTATOR_ENABLED="${PSTROTATOR_ENABLED:-true}"
PSTROTATOR_BIND="${PSTROTATOR_BIND:-0.0.0.0}"
PSTROTATOR_PORT="${PSTROTATOR_PORT:-12040}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
DEVICE_MODEL="${DEVICE_MODEL:-Yaesu G-450DC}"
DEVICE_LINK="${DEVICE_LINK:-ethernet}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-rotator}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
# Written with umask 077 so the local temp copy is never world-readable.
# The password is deliberately NOT here — it lives in the EnvironmentFile.
deploy_tmpfile SEED_CONFIG
# Seed the EnvironmentFile too (password only). Separate temp so the secret
# never rides alongside the non-secret TOML if someone inspects the transfer.
deploy_tmpfile SEED_ENV
{
  echo "# wrc-rotator-bridge configuration. Sensitive values are NOT here — the MQTT"
  echo "# password lives in the EnvironmentFile (wrc-rotator-bridge.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "host = \"$(toml_escape "$HOST_NAME")\""
  echo ""
  echo "[rotor]"
  echo "# AF6SA WRC controller WebSocket endpoint."
  echo "url = \"$(toml_escape "$ROTOR_URL")\""
  echo ""
  echo "[gs232]"
  echo "# Optional GS-232B inbound TCP server for legacy rotator-control software"
  echo "# (PSTRotator, N1MM, rotctld). Orthogonal to the MQTT contract; drives the"
  echo "# same device the bridge does. Disable if not needed."
  echo "enabled = ${GS232_ENABLED}"
  echo "bind = \"$(toml_escape "$GS232_BIND")\""
  echo "port = ${GS232_PORT}"
  echo ""
  echo "[pstrotator]"
  echo "# Optional PSTRotator-compatible inbound UDP listener. PSTRotator sends"
  echo "# XML datagrams to this port (default 12040) to set azimuth or stop the"
  echo "# rotator. Orthogonal to the MQTT contract; drives the same device the bridge"
  echo "# does. Disable if not needed or if PSTRotator uses a different port."
  echo "enabled = ${PSTROTATOR_ENABLED}"
  echo "bind = \"$(toml_escape "$PSTROTATOR_BIND")\""
  echo "port = ${PSTROTATOR_PORT}"
  echo ""
  echo "[device]"
  echo "# Identity published in /meta. link reflects the transport to the WRC."
  echo "model = \"$(toml_escape "$DEVICE_MODEL")\""
  echo "link  = \"$(toml_escape "$DEVICE_LINK")\""
  echo ""
  echo "[mqtt]"
  echo "broker           = \"$(toml_escape "$MQTT_BROKER")\""
  echo '# client_id defaults to "<site>-<station>-<slot>" (model §8).'
  echo "site             = \"$(toml_escape "$MQTT_SITE")\""
  echo "station          = \"$(toml_escape "$MQTT_STATION")\""
  echo "slot             = \"$(toml_escape "$MQTT_SLOT")\""
  echo "location         = \"$(toml_escape "$LOCATION")\""
  echo "user             = \"$(toml_escape "$MQTT_USER")\""
  echo "# password is loaded from WRC_ROTATOR_BRIDGE_MQTT_PASSWORD in wrc-rotator-bridge.env, not here."
  echo "password         = \"\""
  echo "# Antenna-mode slot whose retained /state locks motion (storm/maintenance)"
  echo "# and carries the park azimuth. No retained state = unlocked; \"\" disables."
  echo "ant_mode_slot    = \"ant-mode\""
  echo "# Maintenance nudge bound: a set_az tagged override=maintenance farther than"
  echo "# this many degrees from the readback is refused. Must be > 0."
  echo "nudge_max_deg    = 10"
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
} > "$SEED_CONFIG"

{
  echo "# wrc-rotator-bridge EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the password."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "WRC_ROTATOR_BRIDGE_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# WRC_ROTATOR_BRIDGE_MQTT_PASSWORD=\"...\"   # set on the device (copy from another hf service config)"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=HF rotator to MQTT bridge (wrc-rotator-bridge)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# All non-secret settings come from the config file; the MQTT password comes
# from the EnvironmentFile. No secrets appear on the command line / in the unit.
ExecStart=${INSTALL_DIR}/${BINARY} -config ${CONFIG_FILE}
EnvironmentFile=${ENV_FILE}
Restart=on-failure
RestartSec=5
# Run as a dedicated unprivileged user.
User=${SERVICE_USER}
Group=${SERVICE_USER}
# systemd owns /etc/wrc-rotator-bridge (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
StateDirectory=${SERVICE_NAME}

# Hardening. wrc-rotator-bridge is network-only: it dials the WRC over a WebSocket,
# talks to the MQTT broker, and listens on the GS-232 port. No serial devices,
# no elevated capabilities; the only disk write is the antenna-mode park record
# in the StateDirectory (/var/lib/${SERVICE_NAME}/park.json). PrivateDevices is therefore safe
# (unlike the serial bridges), and RestrictAddressFamilies covers both the
# outbound connections and the inbound GS-232 listen socket.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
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
# Resource ceilings. shari is the single shared host running every station
# service; a leaky bridge with no limit could OOM the whole Pi and take the
# entire station down.
MemoryMax=256M
TasksMax=64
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
# Always remove the transferred seeds (the env one carries the secret) when done.
trap 'rm -f "$SEED_CFG" "$SEED_ENV"' EXIT
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED_CFG" "$CONFIG_FILE" "$SERVICE_USER" config
r_seed_once "$SEED_ENV" "$ENV_FILE" "$SERVICE_USER" "env file"
if [ "$R_SEEDED" = 1 ]; then
  echo "   !! Set WRC_ROTATOR_BRIDGE_MQTT_PASSWORD in $ENV_FILE before relying on the bridge."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. wrc-rotator-bridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set WRC_ROTATOR_BRIDGE_MQTT_PASSWORD if not seeded)"
echo "   Topics:  muehle/hf/rotator/{meta,state,status,cmd}"
echo "   GS-232:     ${GS232_BIND}:${GS232_PORT} (when enabled)"
echo "   PSTRotator: ${PSTROTATOR_BIND}:${PSTROTATOR_PORT} (when enabled)"

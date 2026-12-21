#!/usr/bin/env bash
#
# Deploy ompower-pa-bridge (OM Power OM2000A+ PA bridge) to a Raspberry Pi and
# install it as a hardened systemd service.
#
# The bridge talks to the amplifier's XPort data tunnel (TCP 10001) and
# publishes the PA slot contract to MQTT. It opens no devices and no inbound
# sockets, so the unit runs under the strict network-only sandbox.
#
# Trial first: the default slot is "pa-om", so the bridge runs next to the
# live ACOM bridge (slot "pa") without a clash. To take over muehle/hf/pa,
# stop and disable acom1200s-pa-bridge, then set slot = "pa" in the
# on-device config. A deploy with MQTT_SLOT=pa refuses to run while
# acom1200s-pa-bridge is active on the target: two bridges on one slot share
# the MQTT client id and overwrite each other's /state.
#
# Usage:
#   ./deploy.sh                          # deploy to scmino, slot pa-om
#   AMP_ADDRESS=192.168.1.60 ./deploy.sh # amplifier at another address
#
# Configurable via environment variables (with defaults):
#   SSH_HOST       SSH target           (default: scmino; address it by name)
#   SSH_USER       SSH user             (default: io)
#   SERVICE_NAME   systemd service name (default: ompower-pa-bridge)
#   SERVICE_USER   system user          (default: ompower-pa-bridge)
#   INSTALL_DIR    remote install dir   (default: /opt/ompower-pa-bridge)
#   BINARY         binary name          (default: ompower-pa-bridge)
#
#   AMP_ADDRESS    amp.address          (default: 192.168.1.211, the factory IP)
#   AMP_PORT       amp.port             (default: 10001)
#   ALLOW_MODE     control.allow_mode   (default: false; see CLAUDE.md before you change it)
#   LOCATION       mqtt.location        (default: bauwagen)
#   HOST_NAME      host                 (default: scmino)
#   DEVICE_MODEL   device.model         (default: OM2000A+; the INFO reply overrides it)
#   MAX_POWER_W    device.max_power_w   (default: 1500)
#   LOG_LEVEL      log.level            (default: info)
#   MQTT_BROKER    mqtt.broker          (default: tcp://127.0.0.1:1883, the scmino station broker)
#   MQTT_SITE      mqtt.site            (default: muehle)
#   MQTT_STATION   mqtt.station         (default: hf)
#   MQTT_SLOT      mqtt.slot            (default: pa-om, the trial slot)
#   MQTT_USER      mqtt.user            (default: hf)
#   MQTT_PASSWORD  OMPOWER_PA_BRIDGE_MQTT_PASSWORD (default: empty -> set on the device)
#
# The config (0600 TOML) and the EnvironmentFile with the MQTT password are
# seeded once on the first deploy. Later deploys leave them alone: edit them
# on the device.
#
set -euo pipefail

SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-ompower-pa-bridge}"
SERVICE_USER="${SERVICE_USER:-ompower-pa-bridge}"
INSTALL_DIR="${INSTALL_DIR:-/opt/ompower-pa-bridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/ompower-pa-bridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/ompower-pa-bridge.env}"
BINARY="${BINARY:-ompower-pa-bridge}"
PKG="./cmd/ompower-pa-bridge"

AMP_ADDRESS="${AMP_ADDRESS:-192.168.1.211}"
AMP_PORT="${AMP_PORT:-10001}"
ALLOW_MODE="${ALLOW_MODE:-false}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
DEVICE_MODEL="${DEVICE_MODEL:-OM2000A+}"
MAX_POWER_W="${MAX_POWER_W:-1500}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://127.0.0.1:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-pa-om}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"

case "$ALLOW_MODE" in true|false) ;; *) echo "ALLOW_MODE must be true or false" >&2; exit 2 ;; esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- seed config (used only if none exists on the target) --------------------
deploy_tmpfile SEED_CONFIG
deploy_tmpfile SEED_ENV
{
  echo "# ompower-pa-bridge configuration. The MQTT password is NOT here: it lives in"
  echo "# the EnvironmentFile (ompower-pa-bridge.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "host = \"$(toml_escape "$HOST_NAME")\""
  echo ""
  echo "[amp]"
  echo "# XPort data tunnel. Never port 9999 (the XPort configuration menu)."
  echo "address = \"$(toml_escape "$AMP_ADDRESS")\""
  echo "port    = ${AMP_PORT}"
  echo ""
  echo "[control]"
  echo "# set_mode sends the operate key \"O\", a toggle not yet confirmed on the wire."
  echo "# Keep false until a packet capture confirms it (see CLAUDE.md)."
  echo "allow_mode = ${ALLOW_MODE}"
  echo ""
  echo "[device]"
  echo "model       = \"$(toml_escape "$DEVICE_MODEL")\""
  echo "link        = \"lan\""
  echo "max_power_w = ${MAX_POWER_W}"
  echo ""
  echo "[mqtt]"
  echo "broker   = \"$(toml_escape "$MQTT_BROKER")\""
  echo '# client_id defaults to "<site>-<station>-<slot>".'
  echo "site     = \"$(toml_escape "$MQTT_SITE")\""
  echo "station  = \"$(toml_escape "$MQTT_STATION")\""
  echo "# pa-om = trial next to the ACOM; pa = the PA slot (stop acom1200s-pa-bridge first)."
  echo "slot     = \"$(toml_escape "$MQTT_SLOT")\""
  echo "location = \"$(toml_escape "$LOCATION")\""
  echo "user     = \"$(toml_escape "$MQTT_USER")\""
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
} > "$SEED_CONFIG"
{
  echo "# ompower-pa-bridge EnvironmentFile (read by the systemd unit). Keep 0600."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "OMPOWER_PA_BRIDGE_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# OMPOWER_PA_BRIDGE_MQTT_PASSWORD=\"...\"   # set on the device (same hf account as the other bridges)"
  fi
} > "$SEED_ENV"

deploy_build_go "$PKG"

# --- systemd unit -----------------------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=OM Power PA to MQTT bridge (ompower-pa-bridge)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${INSTALL_DIR}/${BINARY} -config ${CONFIG_FILE}
EnvironmentFile=${ENV_FILE}
Restart=on-failure
RestartSec=5
User=${SERVICE_USER}
Group=${SERVICE_USER}
ConfigurationDirectory=${SERVICE_NAME}
StateDirectory=${SERVICE_NAME}

# Network-only: outbound TCP to the amplifier and the broker, nothing else.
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
MemoryMax=256M
TasksMax=64
StandardOutput=journal
StandardError=journal
SyslogIdentifier=${SERVICE_NAME}

[Install]
WantedBy=multi-user.target
EOF

echo ">> Copying files to ${SSH_TARGET}..."
deploy_scp "$DEPLOY_OUT" "${BINARY}.new"
deploy_scp "$UNIT_FILE" "${SERVICE_NAME}.service"
deploy_scp "$SEED_CONFIG" "${SERVICE_NAME}.config.seed"
deploy_scp "$SEED_ENV" "${SERVICE_NAME}.env.seed"

echo ">> Installing on ${SSH_TARGET}..."
SEED_SLOT="$MQTT_SLOT"
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER CONFIG_DIR CONFIG_FILE ENV_FILE SEED_SLOT <<'REMOTE'
set -euo pipefail
SEED_CFG="/tmp/${SERVICE_NAME}.config.seed"
SEED_ENV="/tmp/${SERVICE_NAME}.env.seed"
trap 'rm -f "$SEED_CFG" "$SEED_ENV"' EXIT
# One bridge per slot: refuse to run on slot "pa" next to a live ACOM bridge.
# The installed configuration wins over the seed (seed-once).
CFG_SLOT="$SEED_SLOT"
if [ -e "$CONFIG_FILE" ]; then
  CFG_SLOT="$(sudo sed -n 's/^slot *= *"\(.*\)".*/\1/p' "$CONFIG_FILE" | head -n1 || true)"
fi
if [ "$CFG_SLOT" = "pa" ] && systemctl is-active --quiet acom1200s-pa-bridge; then
  echo "   !! slot is \"pa\" but acom1200s-pa-bridge is active. Stop and disable it first:" >&2
  echo "      sudo systemctl disable --now acom1200s-pa-bridge" >&2
  exit 1
fi
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED_CFG" "$CONFIG_FILE" "$SERVICE_USER" config
r_seed_once "$SEED_ENV" "$ENV_FILE" "$SERVICE_USER" "env file"
if [ "$R_SEEDED" = 1 ]; then
  echo "   !! Set OMPOWER_PA_BRIDGE_MQTT_PASSWORD in $ENV_FILE before relying on the bridge."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. ompower-pa-bridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set OMPOWER_PA_BRIDGE_MQTT_PASSWORD if not seeded)"

#!/usr/bin/env bash
#
# Deploy hf-mqtt-capture to shari and install it as a passive diagnostic systemd service.
#
# Usage:
#   ./deploy.sh                       # deploy to default host 192.168.1.139
#   SSH_HOST=pi@shari.local ./deploy.sh
#
# Configurable via environment variables (with defaults):
#   SSH_HOST          SSH target            (default: 192.168.1.139)
#   SSH_USER          SSH user              (default: io) [used only if SSH_HOST has no user@]
#   SERVICE_NAME      systemd service name  (default: hf-mqtt-capture)
#   SERVICE_USER      system user to run as (default: hf-mqtt-capture)
#   INSTALL_DIR       remote install dir    (default: /opt/hf-mqtt-capture)
#
#   MQTT_BROKER       broker     value (default: tcp://192.168.1.178:1883)
#   MQTT_USER         user       value (default: hf)
#   MQTT_PASSWORD     password   value (default: empty -> auto-pulled on-device
#                     from an existing hf service env, so a re-seed is self-sufficient)
#   SITE              site       value (default: muehle)
#   STATION           station    value (default: hf)
#   LOG_DIR           log_dir    value (default: /var/log/hf-mqtt-capture)
#   RETENTION_HOURS   retention  value (default: 72)
#
# The MQTT password lives in a 0600 TOML file on the target, NOT in the systemd unit
# or process command line. The config is seeded ONCE on first deploy; subsequent deploys
# leave it untouched so the Pi owns its own settings.
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-192.168.1.139}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-hf-mqtt-capture}"
SERVICE_USER="${SERVICE_USER:-hf-mqtt-capture}"
INSTALL_DIR="${INSTALL_DIR:-/opt/hf-mqtt-capture}"
CONFIG_DIR="${CONFIG_DIR:-/etc/hf-mqtt-capture}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
BINARY="${BINARY:-hf-mqtt-capture}"
PKG="./cmd/hf-mqtt-capture"

MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
SITE="${SITE:-muehle}"
STATION="${STATION:-hf}"
LOG_DIR="${LOG_DIR:-/var/log/hf-mqtt-capture}"
RETENTION_HOURS="${RETENTION_HOURS:-72}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file -----------------------------------------
deploy_tmpfile SEED_CONFIG
{
  echo "# hf-mqtt-capture configuration. Contains the MQTT password -- keep this file 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "broker   = \"$(toml_escape "$MQTT_BROKER")\""
  echo "user     = \"$(toml_escape "$MQTT_USER")\""
  echo "password = \"$(toml_escape "$MQTT_PASSWORD")\""
  echo "site     = \"$(toml_escape "$SITE")\""
  echo "station  = \"$(toml_escape "$STATION")\""
  echo "log_dir  = \"$(toml_escape "$LOG_DIR")\""
  echo "retention_hours = ${RETENTION_HOURS}"
} > "$SEED_CONFIG"

# --- build for the Pi (Linux arm64) ----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=HF MQTT traffic capture recorder (hf-mqtt-capture)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# All settings (including the MQTT password) come from the config file, so no
# secrets appear on the command line / in the unit.
ExecStart=${INSTALL_DIR}/${BINARY} -config ${CONFIG_FILE}
Restart=on-failure
RestartSec=5
# Run as a dedicated unprivileged user (no login, no home).
User=${SERVICE_USER}
Group=${SERVICE_USER}
# systemd manages /etc/hf-mqtt-capture (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
# Hardening. This service only connects to MQTT and writes logs.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
# Allow writing the log directory (the only writable path under strict).
ReadWritePaths=${LOG_DIR}

[Install]
WantedBy=multi-user.target
EOF

# --- copy artifacts to the Pi ----------------------------------------------
echo ">> Copying files to ${SSH_TARGET}..."
deploy_scp "$DEPLOY_OUT" "${BINARY}.new"
deploy_scp "$UNIT_FILE" "${SERVICE_NAME}.service"
deploy_scp "$SEED_CONFIG" "${SERVICE_NAME}.config.seed"

# --- install remotely -------------------------------------------------------
echo ">> Installing on ${SSH_TARGET}..."
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER CONFIG_DIR CONFIG_FILE LOG_DIR <<'REMOTE'
set -euo pipefail
SEED="/tmp/${SERVICE_NAME}.config.seed"
trap 'rm -f "$SEED"' EXIT

r_ensure_user "$SERVICE_USER"

r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
sudo install -d -o "$SERVICE_USER" -g "$SERVICE_USER" -m 0755 "$LOG_DIR"

# Seed the config ONCE: install only if the device has no config yet.
r_seed_once "$SEED" "$CONFIG_FILE" "$SERVICE_USER" config
if [ "$R_SEEDED" = 1 ]; then
  # If the seed has an empty password, pull the shared hf MQTT password from an
  # existing station service env on the device and inject it into the config.
  r_inject_toml_password "$CONFIG_FILE" \
    /etc/acom1200s-pa-bridge/acom1200s-pa-bridge.env \
    /etc/flexbridge/flexbridge.env \
    /etc/tgxl-tuner-bridge/tgxl-tuner-bridge.env
fi

r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. hf-mqtt-capture deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:   ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Captures: ssh ${SSH_TARGET} 'tail -F ${LOG_DIR}/\$(date +%Y-%m-%d)/\$(date +%H).log'"
echo "   Config: ssh ${SSH_TARGET} 'sudo -e ${CONFIG_FILE}'"

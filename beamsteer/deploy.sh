#!/usr/bin/env bash
#
# Deploy beamsteer to a Raspberry Pi and install it as a systemd service.
#
# beamsteer is the HF smart-rotation logic slot (muehle/hf/beam-steer): it
# emulates PstRotator's UDP interface for the contest logger and turns each
# rotate request into an Ultrabeam 180° flip or a rotation to the cheaper lobe.
# No serial device, no HTTP server; one UDP listener. See
# docs/beam-steer-mqtt-api.md.
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@192.168.1.139 ./deploy.sh   # shari
#
# Configurable via environment variables (with defaults):
#   SSH_HOST          SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER          SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME      systemd service name  (default: beamsteer)
#   SERVICE_USER      system user to run as (default: beamsteer)
#   INSTALL_DIR       remote install dir    (default: /opt/beamsteer)
#   BINARY            binary name           (default: beamsteer)
#
#   MQTT_BROKER       mqtt.broker     value (default: tcp://192.168.1.178:1883, the scmino
#                     station broker)
#   MQTT_SITE         mqtt.site       value (default: muehle)
#   MQTT_STATION      mqtt.station    value (default: hf)
#   MQTT_SLOT         mqtt.slot       value (default: beam-steer)
#   MQTT_USER         mqtt.user       value (default: hf)
#   MQTT_PASSWORD     mqtt.password   value (default: empty -> auto-pulled on-device
#                     from an existing hf service env, so a re-seed is self-sufficient)
#   LOCATION          location        value (default: bauwagen)  [published in /meta]
#   HOST_NAME         host            value (default: scmino)     [published in /meta]
#   PST_PORT          pstrotator.port       (default: 12050; replies go to port+1)
#   PST_REPLY         pstrotator.reply      (default: manual; or xml)
#   LOBE_DEG          steer.lobe_deg        (default: 30)
#   BIDIR_LOBE_DEG    steer.bidir_lobe_deg  (default: 45)
#   MAX_AZ            steer.max_az          (default: 360; 450 only once the
#                     G-450 overlap readback is verified)
#
# Configuration (including the MQTT password) lives in a single 0600 TOML file
# on the target, NOT in the systemd unit or process command line. The file is
# SEEDED ONCE on first deploy; later deploys leave it untouched. To change a
# setting, edit the file on the device (or delete it and redeploy to re-seed).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-beamsteer}"
SERVICE_USER="${SERVICE_USER:-beamsteer}"
INSTALL_DIR="${INSTALL_DIR:-/opt/beamsteer}"
CONFIG_DIR="${CONFIG_DIR:-/etc/beamsteer}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
BINARY="${BINARY:-beamsteer}"
PKG="./cmd/beamsteer"

MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-beam-steer}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
PST_PORT="${PST_PORT:-12050}"
PST_REPLY="${PST_REPLY:-manual}"
LOBE_DEG="${LOBE_DEG:-30}"
BIDIR_LOBE_DEG="${BIDIR_LOBE_DEG:-45}"
MAX_AZ="${MAX_AZ:-360}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
# Written with umask 077 so the local temp copy is never world-readable.
deploy_tmpfile SEED_CONFIG
{
  echo "# beamsteer configuration. Contains the MQTT password -- keep this file 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "# Deployment identity, published in /meta (integration model §3)."
  echo "location = \"$(toml_escape "$LOCATION")\""
  echo "host     = \"$(toml_escape "$HOST_NAME")\""
  echo ""
  echo "[mqtt]"
  echo "broker    = \"$(toml_escape "$MQTT_BROKER")\""
  echo '# client_id defaults to "<site>-<station>-<slot>" (model §8).'
  echo "site      = \"$(toml_escape "$MQTT_SITE")\""
  echo "station   = \"$(toml_escape "$MQTT_STATION")\""
  echo "slot      = \"$(toml_escape "$MQTT_SLOT")\""
  echo "user      = \"$(toml_escape "$MQTT_USER")\""
  echo "password  = \"$(toml_escape "$MQTT_PASSWORD")\""
  echo ""
  echo "[pstrotator]"
  echo "# The contest logger's PstRotator target. Query replies go to port+1."
  echo "bind  = \"0.0.0.0\""
  echo "port  = ${PST_PORT}"
  echo "reply = \"$(toml_escape "$PST_REPLY")\"   # manual = \"AZ:xxx.x<CR>\", xml = <PST><AZIMUTH>n</AZIMUTH></PST>"
  echo ""
  echo "[steer]"
  echo "lobe_deg       = ${LOBE_DEG}      # forward/reverse lobe half-width"
  echo "bidir_lobe_deg = ${BIDIR_LOBE_DEG}      # bidirectional lobe half-width (front and back)"
  echo "max_az         = ${MAX_AZ}     # 450 only once the G-450 overlap readback is verified"
  echo "rotator_slot   = \"rotator\""
  echo "ant_ctrl_slot  = \"ant-ctrl\""
  echo "radio_slot     = \"radio\""
  echo "ant_mode_slot  = \"ant-mode\"   # storm/maintenance lock; \"\" disables"
} > "$SEED_CONFIG"

# --- build for the Pi (Linux arm64) ----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=HF smart rotation (beamsteer)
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
# systemd manages /etc/beamsteer (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
# Hardening. No serial/USB devices; the PstRotator UDP port is unprivileged.
# It writes no files, so ProtectSystem=strict needs no ReadWritePaths.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF

# --- copy artifacts to the Pi ----------------------------------------------
echo ">> Copying files to ${SSH_TARGET}..."
deploy_scp "$DEPLOY_OUT" "${BINARY}.new"
deploy_scp "$UNIT_FILE" "${SERVICE_NAME}.service"
# Transfer the seed config to a restrictive temp path; the remote installs it
# only if no config exists yet, then removes the temp copy.
deploy_scp "$SEED_CONFIG" "${SERVICE_NAME}.config.seed"

# --- install remotely -------------------------------------------------------
echo ">> Installing on ${SSH_TARGET}..."
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER CONFIG_DIR CONFIG_FILE <<'REMOTE'
set -euo pipefail
SEED="/tmp/${SERVICE_NAME}.config.seed"
# Always remove the transferred seed (with its secret) when we're done.
trap 'rm -f "$SEED"' EXIT
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED" "$CONFIG_FILE" "$SERVICE_USER" config
if [ "$R_SEEDED" = 1 ]; then
  # If the seed has an empty password (MQTT_PASSWORD not supplied at deploy time),
  # pull the shared hf MQTT password from an existing station service env on the
  # device and inject it into the freshly-installed config — so a re-seed is
  # self-sufficient and the password never leaves the Pi. We inject into the
  # INSTALLED config (in /etc, a non-sticky dir) rather than the /tmp seed
  # because fs.protected_regular blocks root from opening an other-user-owned
  # file in world-writable sticky /tmp for writing; the service-user-owned file
  # in /etc is writable by root (which is how the live config fix worked).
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
echo ">> Done. beamsteer deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:   ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config: ssh ${SSH_TARGET} 'sudo -e ${CONFIG_FILE}'"
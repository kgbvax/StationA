#!/usr/bin/env bash
#
# Deploy autopush to a Raspberry Pi and install it as a systemd service.
#
# autopush is the push relay logic slot (muehle/hf/autopush). It reads the
# 75auto slot (muehle/hf/auto-op) and sends the Live Activity of hf_console
# to the iPhone through APNs (outbound HTTPS). The phone gives its push tokens
# to the relay over HTTP on http.listen (default :8097); the relay answers only
# the sources in http.allowed_sources. Tokens and the card state persist in
# /var/lib/autopush/state.json (systemd StateDirectory). See
# docs/autopush-mqtt-api.md.
#
# Usage:
#   ./deploy.sh                                   # deploy to default host "scmino"
#   APNS_KEY_ID=<10 chars> ./deploy.sh            # first deploy with an APNs key
#
# Configurable via environment variables (with defaults):
#   SSH_HOST          SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER          SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME      systemd service name  (default: autopush)
#   SERVICE_USER      system user to run as (default: autopush)
#   INSTALL_DIR       remote install dir    (default: /opt/autopush)
#   BINARY            binary name           (default: autopush)
#
#   MQTT_BROKER       mqtt.broker     value (default: tcp://192.168.1.178:1883, the scmino
#                     station broker)
#   MQTT_SITE         mqtt.site       value (default: muehle)
#   MQTT_STATION      mqtt.station    value (default: hf)
#   MQTT_SLOT         mqtt.slot       value (default: autopush)
#   MQTT_USER         mqtt.user       value (default: hf)
#   MQTT_PASSWORD     mqtt.password   value (default: empty -> auto-pulled on-device
#                     from an existing hf service env, so a re-seed is self-sufficient)
#   LOCATION          location        value (default: bauwagen)  [published in /meta]
#   HOST_NAME         host            value (default: scmino)    [published in /meta]
#   APNS_KEY_ID       apns.key_id     value (default: empty -> no key_file in the seed,
#                     the relay runs without pushes)
#   APNS_TEAM_ID      apns.team_id    value (default: 8SXNY6X74V)
#   APNS_ENV          apns.environment value (default: sandbox; production for
#                     TestFlight and App Store builds)
#   HTTP_LISTEN       http.listen     value (default: :8097)
#
# Configuration (including the MQTT password) lives in a single 0600 TOML file
# on the target, NOT in the systemd unit or process command line. The file is
# SEEDED ONCE on first deploy; later deploys leave it untouched.
#
# The APNs key (.p8) is never copied by this script and never committed. Put it
# on the target yourself:
#   scp AuthKey_<KEYID>.p8 scmino:/tmp/apns.p8
#   ssh scmino 'sudo install -o autopush -g autopush -m 0600 /tmp/apns.p8 /etc/autopush/apns.p8 && rm /tmp/apns.p8'
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-autopush}"
SERVICE_USER="${SERVICE_USER:-autopush}"
INSTALL_DIR="${INSTALL_DIR:-/opt/autopush}"
CONFIG_DIR="${CONFIG_DIR:-/etc/autopush}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
KEY_FILE="${KEY_FILE:-${CONFIG_DIR}/apns.p8}"
BINARY="${BINARY:-autopush}"
PKG="./cmd/autopush"

MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-autopush}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
APNS_KEY_ID="${APNS_KEY_ID:-}"
APNS_TEAM_ID="${APNS_TEAM_ID:-8SXNY6X74V}"
APNS_ENV="${APNS_ENV:-sandbox}"
HTTP_LISTEN="${HTTP_LISTEN:-:8097}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
# Written with umask 077 so the local temp copy is never world-readable. Keys
# not written here take the binary's defaults; config.example.toml documents
# every key.
deploy_tmpfile SEED_CONFIG
{
  echo "# autopush configuration. Contains the MQTT password -- keep this file 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo "# Every key and its default: config.example.toml in the repo."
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
  echo "[apns]"
  echo "# The .p8 key is placed by hand (see deploy.sh). Empty key_file = no pushes."
  if [ -n "$APNS_KEY_ID" ]; then
    echo "key_file    = \"$(toml_escape "$KEY_FILE")\""
  else
    echo "key_file    = \"\""
  fi
  echo "key_id      = \"$(toml_escape "$APNS_KEY_ID")\""
  echo "team_id     = \"$(toml_escape "$APNS_TEAM_ID")\""
  echo "# sandbox for development builds, production for TestFlight and App Store builds."
  echo "environment = \"$(toml_escape "$APNS_ENV")\""
  echo ""
  echo "[http]"
  echo "listen = \"$(toml_escape "$HTTP_LISTEN")\""
  echo ""
  echo "[state]"
  echo "path = \"/var/lib/${SERVICE_NAME}/state.json\""
} > "$SEED_CONFIG"

# --- build for the Pi (Linux arm64) ----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=Live Activity push relay (autopush)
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
# systemd manages /etc/autopush (config and the APNs key) and /var/lib/autopush
# (push tokens and the card state), both owned by the service user.
ConfigurationDirectory=${SERVICE_NAME}
StateDirectory=${SERVICE_NAME}
StateDirectoryMode=0700
# Hardening. No devices. Outbound HTTPS (APNs) and MQTT, one HTTP listener for
# the token uploads. No IPAddressAllow/Deny: they filter every packet of the
# unit and would block APNs; the handler checks http.allowed_sources itself.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictSUIDSGID=true
RestrictNamespaces=true
RestrictRealtime=true
LockPersonality=true
RemoveIPC=true
CapabilityBoundingSet=
AmbientCapabilities=
MemoryMax=128M
TasksMax=64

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
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER CONFIG_DIR CONFIG_FILE KEY_FILE <<'REMOTE'
set -euo pipefail
SEED="/tmp/${SERVICE_NAME}.config.seed"
# Always remove the transferred seed (with its secret) when we're done.
trap 'rm -f "$SEED"' EXIT
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED" "$CONFIG_FILE" "$SERVICE_USER" config
if [ "$R_SEEDED" = 1 ]; then
  # Pull the shared hf MQTT password from an existing station service env on
  # the device, so the password never leaves the Pi (see antmode/deploy.sh).
  r_inject_toml_password "$CONFIG_FILE" \
    /etc/acom1200s-pa-bridge/acom1200s-pa-bridge.env \
    /etc/flexbridge/flexbridge.env \
    /etc/tgxl-tuner-bridge/tgxl-tuner-bridge.env
fi
if [ ! -f "$KEY_FILE" ]; then
  echo "WARNING: no APNs key at $KEY_FILE. The relay runs without pushes until you place it (see deploy.sh)."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. autopush deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:   ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config: ssh ${SSH_TARGET} 'sudo -e ${CONFIG_FILE}'"

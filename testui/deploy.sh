#!/usr/bin/env bash
#
# Deploy testui (the stationa MQTT relay + schema-aware test UI, binary `testui`) to
# scmino (on shari until 2026-10-02) as a hardened systemd service, so the
# browser can hit the UI on the LAN without running a local server on the workstation.
#
# testui is a network service, not a serial bridge: it connects outbound to the MQTT broker
# (credentials from a 0600 config / TESTUI_MQTT_PASSWORD env) and serves the embedded static
# UI + JSON/SSE API inbound over HTTP. It opens no /dev/tty* devices, so the unit can run
# under a stricter sandbox than the serial bridges (PrivateDevices=true). The HTTP listener
# binds 0.0.0.0:8090 by default so the workstation browser reaches http://scmino:8090.
#
# /api/publish and /api/clear are unauthenticated HTTP endpoints that write to the station
# bus. Binding to the LAN therefore exposes the relay to every host on 192.168.1.0/24 —
# this is intentional for the trusted home LAN; do NOT deploy this default onto an
# untrusted network without adding auth / a reverse proxy in front.
#
# Usage:
#   ./deploy.sh                       # deploy to default host scmino
#   SSH_HOST=io@scmino ./deploy.sh
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: testui)
#   SERVICE_USER    system user to run as (default: testui)
#   INSTALL_DIR     remote install dir    (default: /opt/testui)
#   HTTP_ADDR       http_addr value       (default: 0.0.0.0:8090)
#   SITE            site value            (default: muehle)
#   MQTT_BROKER     mqtt.broker value     (default: tcp://scmino:1883 — the
#                   scmino station broker)
#   MQTT_CLIENT_ID  mqtt.client_id value  (default: testui)
#   MQTT_USER       mqtt.user value       (default: hf)
#   MQTT_PASSWORD   TESTUI_MQTT_PASSWORD  (default: empty -> pulled on-device from an existing hf service env)
#
# Configuration lives in a 0600 TOML file on the target (/etc/testui/config.toml); the MQTT
# password is NOT in the TOML — it is loaded from an EnvironmentFile (/etc/testui/testui.env,
# 0600) so it never appears in the unit file or process command line. Both files are SEEDED
# ONCE on first deploy; subsequent deploys leave the on-device files untouched so the Pi
# owns its own settings. To change a setting after the first deploy, edit the file on the
# device (or delete it and redeploy to re-seed).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-testui}"
SERVICE_USER="${SERVICE_USER:-testui}"
INSTALL_DIR="${INSTALL_DIR:-/opt/testui}"
CONFIG_DIR="${CONFIG_DIR:-/etc/testui}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/testui.env}"
BINARY="${BINARY:-testui}"
PKG="./cmd/testui"

HTTP_ADDR="${HTTP_ADDR:-0.0.0.0:8090}"
SITE="${SITE:-muehle}"
MQTT_BROKER="${MQTT_BROKER:-tcp://scmino:1883}"
MQTT_CLIENT_ID="${MQTT_CLIENT_ID:-testui}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
deploy_tmpfile SEED_CONFIG
deploy_tmpfile SEED_ENV
{
  echo "# testui configuration. Sensitive values are NOT here — the MQTT password lives"
  echo "# in the EnvironmentFile (testui.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "# Serve the UI + HTTP API here. 0.0.0.0 binds the LAN so the workstation browser"
  echo "# reaches http://scmino:8090 without a local server."
  echo "http_addr = \"$(toml_escape "$HTTP_ADDR")\""
  echo "site      = \"$(toml_escape "$SITE")\"   # subscribe <site>/# ; browser may only publish under <site>/"
  echo ""
  echo "[mqtt]"
  echo "broker    = \"$(toml_escape "$MQTT_BROKER")\""
  echo "client_id = \"$(toml_escape "$MQTT_CLIENT_ID")\"   # distinct from any slot-derived bridge client ID"
  echo "user      = \"$(toml_escape "$MQTT_USER")\""
  echo "# password is loaded from TESTUI_MQTT_PASSWORD in testui.env, not here."
  echo "password  = \"\""
} > "$SEED_CONFIG"

{
  echo "# testui EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the password."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "TESTUI_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# TESTUI_MQTT_PASSWORD=\"...\"   # auto-pulled on-device from an existing hf service env if available"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=stationa test UI — MQTT relay + schema-aware browser console (testui)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# All non-secret settings come from the config file; the MQTT password comes from the
# EnvironmentFile. No secrets appear on the command line / in the unit.
ExecStart=${INSTALL_DIR}/${BINARY} -config ${CONFIG_FILE}
EnvironmentFile=${ENV_FILE}
Restart=on-failure
RestartSec=5
# Run as a dedicated unprivileged user (no login, no home).
User=${SERVICE_USER}
Group=${SERVICE_USER}
ConfigurationDirectory=${SERVICE_NAME}
StateDirectory=${SERVICE_NAME}

# Hardening. testui needs: inbound TCP for the HTTP listener, outbound TCP to the MQTT
# broker, and nothing else — no disk writes, no serial, no elevated capabilities.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
# AF_INET/AF_INET6 cover both the inbound HTTP listen and the outbound MQTT connect.
RestrictAddressFamilies=AF_INET AF_INET6
RestrictNamespaces=true
LockPersonality=true
RestrictRealtime=true
RestrictSUIDSGID=true
RemoveIPC=true
CapabilityBoundingSet=
AmbientCapabilities=
ReadWritePaths=/var/lib/${SERVICE_NAME}
# Resource ceilings. The host Pi is shared with other services; cap this small static
# binary so a runaway can never OOM the whole Pi. The tree is in-memory, so 128M is ample.
MemoryMax=128M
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
deploy_scp "$SEED_CONFIG" "${SERVICE_NAME}.config.seed"
deploy_scp "$SEED_ENV" "${SERVICE_NAME}.env.seed"

# --- install remotely -------------------------------------------------------
echo ">> Installing on ${SSH_TARGET}..."
# deploy_remote passes SEED_HAS_PASSWORD to the Pi by name.
# shellcheck disable=SC2034
SEED_HAS_PASSWORD=0
# shellcheck disable=SC2034
[[ -n "$MQTT_PASSWORD" ]] && SEED_HAS_PASSWORD=1
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER CONFIG_DIR CONFIG_FILE ENV_FILE SEED_HAS_PASSWORD <<'REMOTE'
set -euo pipefail
SEED_CFG="/tmp/${SERVICE_NAME}.config.seed"
SEED_ENV="/tmp/${SERVICE_NAME}.env.seed"
trap 'rm -f "$SEED_CFG" "$SEED_ENV"' EXIT
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED_CFG" "$CONFIG_FILE" "$SERVICE_USER" config
# Seed the EnvironmentFile ONCE. If the deploy did not supply a password, try to pull the
# shared `hf` MQTT password from an existing station service env on the device so the
# secret never leaves the Pi. Rewrite the var name to TESTUI_MQTT_PASSWORD.
if [ -e "$ENV_FILE" ]; then
  echo "   env file exists at $ENV_FILE -- leaving it untouched (seed-once)."
elif [ "$SEED_HAS_PASSWORD" = 1 ]; then
  # The operator passed MQTT_PASSWORD: seed it as is, do not pull another one.
  r_seed_once "$SEED_ENV" "$ENV_FILE" "$SERVICE_USER" "env file"
else
  pw=""
  for f in \
    /etc/acom1200s-pa-bridge/acom1200s-pa-bridge.env \
    /etc/flexbridge/flexbridge.env \
    /etc/antenna-select/antenna-select.env \
    /etc/wrc-rotator-bridge/wrc-rotator-bridge.env \
    /etc/tgxl-tuner-bridge/tgxl-tuner-bridge.env ; do
    # These env files are 0600 owned by their service users, so test readability via sudo
    # (not `[ -r ]`, which runs as the deploying user and would skip every file).
    sudo test -r "$f" || continue
    # `|| true`: an env file without a password line must not end the block (pipefail).
    v=$(sudo grep -hE '^[A-Z0-9_]*MQTT_PASSWORD=' "$f" 2>/dev/null | head -1 | sed -E 's/^[^=]*=//; s/^"(.*)"$/\1/') || true
    [ -n "$v" ] && pw="$v" && break
  done
  if [ -n "$pw" ]; then
    ( umask 077; printf 'TESTUI_MQTT_PASSWORD="%s"\n' "$pw" > "$SEED_ENV" )
    sudo install -o "$SERVICE_USER" -g "$SERVICE_USER" -m 0600 "$SEED_ENV" "$ENV_FILE"
    echo "   seeded env file at $ENV_FILE (0600) — password pulled on-device from an existing hf service env."
  else
    sudo install -o "$SERVICE_USER" -g "$SERVICE_USER" -m 0600 "$SEED_ENV" "$ENV_FILE"
    echo "   seeded env file at $ENV_FILE (0600)."
    echo "   !! Set TESTUI_MQTT_PASSWORD in $ENV_FILE before relying on testui (no hf service env found to copy from)."
  fi
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. testui deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   UI:      http://${SSH_HOST##*@}:${HTTP_ADDR##*:}   (bound to ${HTTP_ADDR})"
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set TESTUI_MQTT_PASSWORD if not seeded)"
echo "   NOTE: /api/publish + /api/clear are unauthenticated; the HTTP listener is LAN-wide."
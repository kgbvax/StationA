#!/usr/bin/env bash
#
# Deploy tgxl-tuner-bridge (the Tuner Genius XL bridge, binary `tgxl-tuner-bridge`)
# to a Raspberry Pi and install it as a hardened systemd service.
#
# tgxl-tuner-bridge bridges the FlexRadio Tuner Genius XL (1x3) to MQTT on
# the station three-plane topics (muehle/hf/tuner/{meta,state,status,cmd}). It
# dials the TGXL over its TCP API (default 192.168.1.145:9010),
# publishes SWR / forward power / relay state, and subscribes to /cmd
# (set_inline, set_operate, set_antenna, tune). It is network-only — no serial devices — so the unit runs
# under the strictest sandbox (PrivateDevices=true) with only AF_INET/AF_INET6
# for the outbound TCP+MQTT.
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@192.168.1.139 ./deploy.sh   # shari
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: tgxl-tuner-bridge)
#   SERVICE_USER    system user to run as (default: tgxl-tuner-bridge)
#   INSTALL_DIR     remote install dir    (default: /opt/tgxl-tuner-bridge)
#   BINARY          binary name           (default: tgxl-tuner-bridge)
#
#   TUNER_ADDRESS   tuner.address value   (default: 192.168.1.145:9010)
#   LOCATION        location value        (default: bauwagen)  [published in /meta]
#   HOST_NAME       host value            (default: scmino)     [published in /meta]
#   DEVICE_MODEL    device.model value    (default: Tuner Genius XL)
#   DEVICE_LINK     device.link value     (default: ethernet)
#   LOG_LEVEL       log.level value       (default: info)
#   MQTT_BROKER     mqtt.broker value     (default: tcp://192.168.1.178:1883, the scmino station broker)
#   MQTT_SITE       mqtt.site             (default: muehle)
#   MQTT_STATION    mqtt.station           (default: hf)
#   MQTT_SLOT       mqtt.slot             (default: tuner)
#   MQTT_USER       mqtt.user             (default: hf)
#   MQTT_PASSWORD   TGXL_TUNER_BRIDGE_MQTT_PASSWORD (default: empty -> set on device)
#
# Configuration lives in a 0600 TOML file on the target
# (/etc/tgxl-tuner-bridge/config.toml); the MQTT password is NOT in the TOML — it
# is loaded from an EnvironmentFile (/etc/tgxl-tuner-bridge/tgxl-tuner-bridge.env,
# 0600) so it never appears in the unit file or process command line. Both files
# are SEEDED ONCE on first deploy from the variables above; subsequent deploys
# leave the on-device files untouched so the Pi owns its own settings. To change
# a setting after the first deploy, edit the file on the device (or delete it
# and redeploy to re-seed).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-tgxl-tuner-bridge}"
SERVICE_USER="${SERVICE_USER:-tgxl-tuner-bridge}"
INSTALL_DIR="${INSTALL_DIR:-/opt/tgxl-tuner-bridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/tgxl-tuner-bridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/tgxl-tuner-bridge.env}"
BINARY="${BINARY:-tgxl-tuner-bridge}"
PKG="./cmd/tgxl-tuner-bridge"

TUNER_ADDRESS="${TUNER_ADDRESS:-192.168.1.145:9010}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
DEVICE_MODEL="${DEVICE_MODEL:-Tuner Genius XL}"
DEVICE_LINK="${DEVICE_LINK:-ethernet}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-tuner}"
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
  echo "# tgxl-tuner-bridge configuration. Sensitive values are NOT here — the MQTT"
  echo "# password lives in the EnvironmentFile (tgxl-tuner-bridge.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "host = \"$(toml_escape "$HOST_NAME")\""
  echo ""
  echo "[tuner]"
  echo "# Tuner Genius XL TCP endpoint (host:port, API port 9010)."
  echo "address = \"$(toml_escape "$TUNER_ADDRESS")\""
  echo ""
  echo "[device]"
  echo "# Identity published in /meta. link reflects the transport to the ATU."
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
  echo "# Home Assistant discovery is rendered by the standalone hadiscovery consumer"
  echo "# from this bridge's expose block in /meta (model §9) — no embedded discovery."
  echo "user             = \"$(toml_escape "$MQTT_USER")\""
  echo "# password is loaded from TGXL_TUNER_BRIDGE_MQTT_PASSWORD in the EnvironmentFile, not here."
  echo "password         = \"\""
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
} > "$SEED_CONFIG"

{
  echo "# tgxl-tuner-bridge EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the password."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "TGXL_TUNER_BRIDGE_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# TGXL_TUNER_BRIDGE_MQTT_PASSWORD=\"...\"   # set on the device (copy from another hf service config)"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=FlexRadio Tuner Genius XL to MQTT bridge (tgxl-tuner-bridge)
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
# systemd owns /etc/tgxl-tuner-bridge (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
StateDirectory=${SERVICE_NAME}

# Hardening. tgxl-tuner-bridge is network-only: it dials the TGXL over a
# TCP socket and talks to the MQTT broker. No serial devices, no disk writes,
# no elevated capabilities. PrivateDevices is therefore safe (unlike the serial
# bridges), and RestrictAddressFamilies covers the outbound connections.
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
# Resource ceilings. scmino/shari are shared hosts running many station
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
  echo "   !! Set TGXL_TUNER_BRIDGE_MQTT_PASSWORD in $ENV_FILE before relying on the bridge."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. tgxl-tuner-bridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set TGXL_TUNER_BRIDGE_MQTT_PASSWORD if not seeded)"
echo "   Topics:  muehle/hf/tuner/{meta,state,status,cmd}"
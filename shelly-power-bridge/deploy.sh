#!/usr/bin/env bash
#
# Deploy shelly-power-bridge (binary `shelly-power-bridge`) to a Raspberry Pi and
# install it as a hardened systemd service.
#
# shelly-power-bridge fronts one or more Shelly Gen2+ smart plugs that speak
# MQTT natively, translating them into site-level station integration-model
# `power` slots (muehle/power/<slot>/{meta,state,status,cmd}). It is a compound
# bridge: one process fronts N Shelies, each [[slot]] running its own paho
# client with its own LWT. It subscribes to the Shelly native
# "<id>/status/switch:0" + "<id>/online" topics and the canonical /cmd, and
# commands the Shelly over "<id>/rpc" (Gen2+ RPC-over-MQTT). It is network-only
# (no serial devices), so the unit runs under the strictest sandbox
# (PrivateDevices=true) with only AF_INET/AF_INET6 for the outbound MQTT.
#
# Usage:
#   ./deploy.sh                       # deploy to default host scmino
#   SSH_HOST=io@192.168.1.139 ./deploy.sh   # shari (former host, disabled there)
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: shelly-power-bridge)
#   SERVICE_USER    system user to run as (default: shelly-power-bridge)
#   INSTALL_DIR     remote install dir    (default: /opt/shelly-power-bridge)
#   BINARY          binary name           (default: shelly-power-bridge)
#
#   HOST_NAME       host value            (default: scmino)    [published in /meta]
#   LOG_LEVEL       log.level value       (default: info)
#   MQTT_BROKER     mqtt.broker value     (default: tcp://192.168.1.178:1883, scmino;
#                   the Shelly plugs must publish to this same broker)
#   MQTT_SITE       mqtt.site             (default: muehle)
#   MQTT_USER       mqtt.user             (default: hf)
#   MQTT_PASSWORD   SHELLY_POWER_BRIDGE_MQTT_PASSWORD (default: empty -> set on device)
#
#   PSU_SHELLY_ID     [[slot]] shelly_id for the 13.8 V PSU plug
#   ANTENNAS_SHELLY_ID [[slot]] shelly_id for the antenna-power plug (rotators + RCU-06)
#   PC_SHELLY_ID       [[slot]] shelly_id for the shack-PC (bwpc) mains plug
#
# Per-slot [[slot]] blocks are seeded from the example config. The Shelly ids
# (PSU_SHELLY_ID / ANTENNAS_SHELLY_ID / PC_SHELLY_ID) MUST be set to the real
# Gen2 device ids of the plugs; deploy refuses to SEED a placeholder id (an
# existing on-device config is left alone either way). Other slot fields
# (station/slot/device_model/device_serial/feeds) keep their example values —
# edit the on-device config.toml after first deploy to correct them.
#
# Configuration lives in a 0600 TOML file on the target
# (/etc/shelly-power-bridge/config.toml); the MQTT password is NOT in the TOML —
# it is loaded from an EnvironmentFile
# (/etc/shelly-power-bridge/shelly-power-bridge.env, 0600) so it never appears in
# the unit file or process command line. Both files are SEEDED ONCE on first
# deploy from the variables above; subsequent deploys leave the on-device files
# untouched so the Pi owns its own settings. To change a setting after the first
# deploy, edit the file on the device (or delete it and redeploy to re-seed).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-shelly-power-bridge}"
SERVICE_USER="${SERVICE_USER:-shelly-power-bridge}"
INSTALL_DIR="${INSTALL_DIR:-/opt/shelly-power-bridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/shelly-power-bridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/shelly-power-bridge.env}"
BINARY="${BINARY:-shelly-power-bridge}"
PKG="./cmd/shelly-power-bridge"

HOST_NAME="${HOST_NAME:-scmino}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"

# Shelly Gen2+ device ids (MQTT prefixes). MUST be set to the real plug ids
# before first deploy; a placeholder is refused.
PSU_SHELLY_ID="${PSU_SHELLY_ID:-shellyplug-s-A71704}"   # "TrxPsu", Gen1 Plug S, 192.168.1.150
ANTENNAS_SHELLY_ID="${ANTENNAS_SHELLY_ID:-shellyplugsg3-e4b063d86c98}"   # "antennasPwr", 192.168.1.198
PC_SHELLY_ID="${PC_SHELLY_ID:-shellyplugsg3-e4b063e3cba8}"   # bwpc plug, 192.168.1.176
PLACEHOLDER_IDS=0
# shellcheck disable=SC2034  # passed to the remote block by deploy_remote
case "$PSU_SHELLY_ID $ANTENNAS_SHELLY_ID $PC_SHELLY_ID" in
  *aabbccddeeff*|*112233445566*|*ccddeeff0011*|*ddeeff001122*) PLACEHOLDER_IDS=1 ;;
esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
deploy_tmpfile SEED_CONFIG
# Seed the EnvironmentFile too (password only). Separate temp so the secret
# never rides alongside the non-secret TOML if someone inspects the transfer.
deploy_tmpfile SEED_ENV
{
  echo "# shelly-power-bridge configuration. Sensitive values are NOT here — the MQTT"
  echo "# password lives in the EnvironmentFile (shelly-power-bridge.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "host = \"$(toml_escape "$HOST_NAME")\""
  echo ""
  echo "[mqtt]"
  echo "broker           = \"$(toml_escape "$MQTT_BROKER")\""
  echo '# client_id defaults to "<site>-<station>-<slot>" PER slot when empty.'
  echo "site             = \"$(toml_escape "$MQTT_SITE")\""
  echo "# Home Assistant discovery is rendered by the standalone hadiscovery consumer"
  echo "# from each slot's expose block in /meta (model §9) — no embedded discovery."
  echo "user             = \"$(toml_escape "$MQTT_USER")\""
  echo "# password is loaded from SHELLY_POWER_BRIDGE_MQTT_PASSWORD in the EnvironmentFile, not here."
  echo "password         = \"\""
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
  echo ""
  echo "# --- 13.8 V PSU (site-level DC rail; feeds both HF and UHF) ---"
  echo "[[slot]]"
  echo "station       = \"power\""
  echo "slot          = \"psu-13v8\""
  echo "location      = \"bauwagen\""
  echo "device_model  = \"Shelly Plug S\""
  echo "device_serial = \"$(toml_escape "$PSU_SHELLY_ID")\""
  echo "generation    = \"gen1\""
  echo "shelly_id     = \"$(toml_escape "$PSU_SHELLY_ID")\""
  echo "fail_safe     = \"on\""
  echo "feeds = ["
  echo "  \"hf/radio\", \"uhf/radio\", \"hf/tuner\","
  echo "  \"hf/ant-switch\", \"hf/switch\","
  echo "]"
  echo ""
  echo "# --- antenna power (HF + UHF rotators, Ultrabeam RCU-06) ---"
  echo "[[slot]]"
  echo "station       = \"power\""
  echo "slot          = \"antennas\""
  echo "location      = \"bauwagen\""
  echo "device_model  = \"Shelly Plug S Gen3\""
  echo "device_serial = \"$(toml_escape "$ANTENNAS_SHELLY_ID")\""
  echo "shelly_id     = \"$(toml_escape "$ANTENNAS_SHELLY_ID")\""
  echo "fail_safe     = \"on\""
  echo "feeds = ["
  echo "  \"hf/ant-ctrl\", \"hf/rotator\", \"uhf/az-rotator\", \"uhf/el-rotator\","
  echo "]"
  echo ""
  echo "# --- shack PC (bwpc) mains — powerseq turns it on, never off ---"
  echo "[[slot]]"
  echo "station       = \"power\""
  echo "slot          = \"shack-pc-mains\""
  echo "location      = \"bauwagen\""
  echo "device_model  = \"Shelly Plug S Gen3\""
  echo "device_serial = \"$(toml_escape "$PC_SHELLY_ID")\""
  echo "shelly_id     = \"$(toml_escape "$PC_SHELLY_ID")\""
  echo "fail_safe     = \"on\""
  echo "feeds = ["
  echo "  \"power/shack-pc\", \"uhf/sat-track\","
  echo "]"
} > "$SEED_CONFIG"

{
  echo "# shelly-power-bridge EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the password."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "SHELLY_POWER_BRIDGE_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# SHELLY_POWER_BRIDGE_MQTT_PASSWORD=\"...\"   # set on the device (copy from another hf service config)"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=Shelly Gen2+ smart-plug to MQTT bridge (shelly-power-bridge)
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
# systemd owns /etc/shelly-power-bridge (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
StateDirectory=${SERVICE_NAME}

# Hardening. shelly-power-bridge is network-only: it talks to the MQTT broker
# (which the Shelies are also clients of). No serial devices, no disk writes,
# no elevated capabilities. PrivateDevices is therefore safe (unlike the serial
# bridges), and RestrictAddressFamilies covers the outbound MQTT connection.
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
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER CONFIG_DIR CONFIG_FILE ENV_FILE PLACEHOLDER_IDS <<'REMOTE'
set -euo pipefail
SEED_CFG="/tmp/${SERVICE_NAME}.config.seed"
SEED_ENV="/tmp/${SERVICE_NAME}.env.seed"
# Always remove the transferred seeds (the env one carries the secret) when done.
trap 'rm -f "$SEED_CFG" "$SEED_ENV"' EXIT
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
# Seed the config ONCE: install only if the device has no config yet.
if [ -e "$CONFIG_FILE" ]; then
  echo "   config exists at $CONFIG_FILE -- leaving it untouched (seed-once)."
elif [ "$PLACEHOLDER_IDS" = "1" ]; then
  echo "!! refusing to seed $CONFIG_FILE with placeholder Shelly ids:" >&2
  echo "!! set PSU_SHELLY_ID / ANTENNAS_SHELLY_ID / PC_SHELLY_ID to the real device ids." >&2
  exit 1
else
  sudo install -o "$SERVICE_USER" -g "$SERVICE_USER" -m 0600 "$SEED_CFG" "$CONFIG_FILE"
  echo "   seeded config at $CONFIG_FILE (0600, owner $SERVICE_USER)."
  echo "   !! Verify the [[slot]] shelly_id values match your physical Sh plugs before relying on the bridge."
fi
# Seed the EnvironmentFile ONCE too (holds the MQTT password).
r_seed_once "$SEED_ENV" "$ENV_FILE" "$SERVICE_USER" "env file"
if [ "$R_SEEDED" = 1 ]; then
  echo "   !! Set SHELLY_POWER_BRIDGE_MQTT_PASSWORD in $ENV_FILE before relying on the bridge."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. shelly-power-bridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set SHELLY_POWER_BRIDGE_MQTT_PASSWORD if not seeded)"
echo "   Topics:  muehle/power/{psu-13v8,antennas,shack-pc-mains}/{meta,state,status,cmd}"
echo "   !! Verify each [[slot]] shelly_id in ${CONFIG_FILE} matches the real Shelly device id."
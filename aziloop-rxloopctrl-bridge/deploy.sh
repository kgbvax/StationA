#!/usr/bin/env bash
#
# Deploy aziloop-rxloopctrl-bridge (the AziLoop DF-72 bridge) to a Raspberry Pi and
# install it as a hardened systemd service.
#
# It polls the AziLoop API over UDP (default bwpc:8020), publishes the state of
# the receive loop on muehle/hf/rx-loop-ctrl/{meta,state,status,cmd} and runs
# its /cmd. It is network-only, so the unit runs under the strictest sandbox
# (PrivateDevices=true) with only AF_INET/AF_INET6.
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@shari ./deploy.sh   # another host
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: aziloop-rxloopctrl-bridge)
#   SERVICE_USER    system user to run as (default: aziloop-rxloopctrl-bridge)
#   INSTALL_DIR     remote install dir    (default: /opt/aziloop-rxloopctrl-bridge)
#   BINARY          binary name           (default: aziloop-rxloopctrl-bridge)
#
#   AZILOOP_ADDRESS aziloop.address value (default: bwpc:8020)
#   RX_INPUT        aziloop.rx_input      (default: rx_a)  [radio input with the loop]
#   RX_INPUT_MAIN   aziloop.rx_input_main (default: ant1)  [radio input with the transmit antenna]
#   LOCATION        location value        (default: bauwagen)  [published in /meta]
#   HOST_NAME       host value            (default: scmino)     [published in /meta]
#   DEVICE_MODEL    device.model value    (default: AziLoop DF-72)
#   DEVICE_LINK     device.link value     (default: ethernet)
#   LOG_LEVEL       log.level value       (default: info)
#   MQTT_BROKER     mqtt.broker value     (default: tcp://scmino:1883, the scmino station broker)
#   MQTT_SITE       mqtt.site             (default: muehle)
#   MQTT_STATION    mqtt.station           (default: hf)
#   MQTT_SLOT       mqtt.slot             (default: rx-loop-ctrl)
#   MQTT_USER       mqtt.user             (default: hf)
#   MQTT_PASSWORD   AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD (default: empty -> set on device)
#
# Configuration lives in a 0600 TOML file on the target
# (/etc/aziloop-rxloopctrl-bridge/config.toml); the MQTT password is NOT in the TOML — it
# is loaded from an EnvironmentFile (/etc/aziloop-rxloopctrl-bridge/aziloop-rxloopctrl-bridge.env,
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
SERVICE_NAME="${SERVICE_NAME:-aziloop-rxloopctrl-bridge}"
SERVICE_USER="${SERVICE_USER:-aziloop-rxloopctrl-bridge}"
INSTALL_DIR="${INSTALL_DIR:-/opt/aziloop-rxloopctrl-bridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/aziloop-rxloopctrl-bridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/aziloop-rxloopctrl-bridge.env}"
BINARY="${BINARY:-aziloop-rxloopctrl-bridge}"
PKG="./cmd/aziloop-rxloopctrl-bridge"

AZILOOP_ADDRESS="${AZILOOP_ADDRESS:-bwpc:8020}"
RX_INPUT="${RX_INPUT:-rx_a}"
RX_INPUT_MAIN="${RX_INPUT_MAIN:-ant1}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
DEVICE_MODEL="${DEVICE_MODEL:-AziLoop DF-72}"
DEVICE_LINK="${DEVICE_LINK:-ethernet}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://scmino:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-rx-loop-ctrl}"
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
  echo "# aziloop-rxloopctrl-bridge configuration. Sensitive values are NOT here — the MQTT"
  echo "# password lives in the EnvironmentFile (aziloop-rxloopctrl-bridge.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "host = \"$(toml_escape "$HOST_NAME")\""
  echo ""
  echo "[aziloop]"
  echo "# UDP endpoint of the AziLoop API: the PC with the AziLoop app, later the CIU."
  echo "address = \"$(toml_escape "$AZILOOP_ADDRESS")\""
  echo "# Radio inputs (select_rx of hf/radio), published for consumers."
  echo "rx_input      = \"$(toml_escape "$RX_INPUT")\""
  echo "rx_input_main = \"$(toml_escape "$RX_INPUT_MAIN")\""
  echo ""
  echo "[device]"
  echo "# Identity published in /meta. link reflects the transport to the loop controller."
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
  echo "# password is loaded from AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD in the EnvironmentFile, not here."
  echo "password         = \"\""
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
} > "$SEED_CONFIG"

{
  echo "# aziloop-rxloopctrl-bridge EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the password."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD=\"...\"   # set on the device (copy from another hf service config)"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=QuietRadio AziLoop DF-72 to MQTT bridge (aziloop-rxloopctrl-bridge)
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
# systemd owns /etc/aziloop-rxloopctrl-bridge (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
StateDirectory=${SERVICE_NAME}

# Hardening. aziloop-rxloopctrl-bridge is network-only: it polls the
# AziLoop over UDP and talks to the MQTT broker. No serial devices, no disk writes,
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
  echo "   !! Set AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD in $ENV_FILE before relying on the bridge."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. aziloop-rxloopctrl-bridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set AZILOOP_RXLOOPCTRL_BRIDGE_MQTT_PASSWORD if not seeded)"
echo "   Topics:  muehle/hf/rx-loop-ctrl/{meta,state,status,cmd}"
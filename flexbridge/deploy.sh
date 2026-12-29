#!/usr/bin/env bash
#
# Deploy flexbridge to a Raspberry Pi and install it as a systemd service.
#
# flexbridge is a read-only, network-only bridge: it talks to a FlexRadio
# 6000-series radio over TCP (SmartSDR API, port 4992) + UDP (discovery and
# the VITA-49 meter stream) and mirrors state to MQTT. No serial device, no
# HTTP server, no local disk writes — so the unit needs no DeviceAllow,
# SupplementaryGroups, or udev rule, and can run under a strict sandbox.
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@192.168.1.139 ./deploy.sh   # shari
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: flexbridge)
#   SERVICE_USER    system user to run as (default: flexbridge)
#   INSTALL_DIR     remote install dir    (default: /opt/flexbridge)
#   BINARY          binary name           (default: flexbridge)
#
#   RADIO_HOST      radio_host value        (default: 192.168.1.118, the FLEX-8400; empty -> UDP autodiscovery)
#   RADIO_SERIAL    radio_serial value      (default: empty -> first discovered radio)
#   LOCATION        location value          (default: bauwagen)  [published in /meta]
#   LOG_LEVEL       log.level value         (default: info)
#   MQTT_BROKER     mqtt.broker value       (default: tcp://192.168.1.178:1883, the scmino station broker)
#   MQTT_SITE       mqtt.site               (default: muehle)
#   MQTT_STATION    mqtt.station            (default: hf)
#   MQTT_SLOT       mqtt.slot               (default: radio)
#   MQTT_USER       mqtt.user               (default: hf)
#   MQTT_PASSWORD   FLEXBRIDGE_MQTT_PASSWORD (default: empty -> set on device)
#   DISCOVERY_PREFIX mqtt.discovery_prefix  (default: homeassistant)
#   RIGCTLD_LISTEN  rigctld.listen          (default: 0.0.0.0:4535; empty = off)
#
# Configuration lives in a single 0600 TOML file on the target
# (/etc/flexbridge/config.toml); the MQTT password is NOT in the TOML — it is
# loaded from an EnvironmentFile (/etc/flexbridge/flexbridge.env, 0600) so it
# never appears in the unit file or process command line. Both files are
# SEEDED ONCE on first deploy from the variables above; subsequent deploys
# leave the on-device files untouched so the Pi owns its own settings. To
# change a setting after the first deploy, edit the file on the device (or
# delete it and redeploy to re-seed).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-flexbridge}"
SERVICE_USER="${SERVICE_USER:-flexbridge}"
INSTALL_DIR="${INSTALL_DIR:-/opt/flexbridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/flexbridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/flexbridge.env}"
BINARY="${BINARY:-flexbridge}"
PKG="./cmd/flexbridge"

RADIO_HOST="${RADIO_HOST:-192.168.1.118}"
RADIO_SERIAL="${RADIO_SERIAL:-}"
LOCATION="${LOCATION:-bauwagen}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-radio}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
DISCOVERY_PREFIX="${DISCOVERY_PREFIX:-homeassistant}"
RIGCTLD_LISTEN="${RIGCTLD_LISTEN:-0.0.0.0:4535}"   # Hamlib rigctld emulation; "" = off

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
  echo "# flexbridge configuration. Sensitive values are NOT here — the MQTT"
  echo "# password lives in the EnvironmentFile (flexbridge.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo "# Radio connection. Leave radio_host empty for UDP autodiscovery."
  echo "radio_host   = \"$(toml_escape "$RADIO_HOST")\""
  echo "radio_serial = \"$(toml_escape "$RADIO_SERIAL")\""
  echo ""
  echo "[mqtt]"
  echo "broker           = \"$(toml_escape "$MQTT_BROKER")\""
  echo '# client_id defaults to "<site>-<station>-<slot>" (model §8).'
  echo "site             = \"$(toml_escape "$MQTT_SITE")\""
  echo "station          = \"$(toml_escape "$MQTT_STATION")\""
  echo "slot             = \"$(toml_escape "$MQTT_SLOT")\""
  echo "location         = \"$(toml_escape "$LOCATION")\""
  echo "discovery_prefix = \"$(toml_escape "$DISCOVERY_PREFIX")\""
  echo "# Legacy embedded HA discovery is OFF by default; the standalone hadiscovery"
  echo "# consumer renders discovery from this bridge's expose block in /meta (model §9)."
  echo "publish_ha_discovery = false"
  echo "user             = \"$(toml_escape "$MQTT_USER")\""
  echo "# password is loaded from FLEXBRIDGE_MQTT_PASSWORD in flexbridge.env, not here."
  echo "password         = \"\""
  echo ""
  echo "# Hamlib rigctld emulation (WSJT-X, Log4OM, DXLog, fldigi: rig type Hamlib NET rigctl)."
  echo "# Empty = off. A running device keeps its own config: add this section by hand there."
  echo "[rigctld]"
  echo "listen = \"$(toml_escape "$RIGCTLD_LISTEN")\""
  echo ""
  echo "# Maximum RF power of the radio: 60 W while the PA is in operate, 100 W in standby."
  echo "[power_limit]"
  echo "mechanism    = \"native\""
  echo "pa_operate_w = 60"
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
} > "$SEED_CONFIG"

{
  echo "# flexbridge EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the password."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "FLEXBRIDGE_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# FLEXBRIDGE_MQTT_PASSWORD=\"...\"   # set on the device (copy from another hf service config)"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=FlexRadio 6000-series to MQTT bridge (flexbridge)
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
User=${SERVICE_USER}
Group=${SERVICE_USER}
# systemd owns /etc/flexbridge (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
# A writable state dir (unused today, reserved for future on-disk state).
StateDirectory=${SERVICE_NAME}

# Hardening. flexbridge needs only outbound TCP (radio 4992 + MQTT) and local
# UDP sockets (discovery broadcast + meter stream) — no serial, no disk, no
# elevated capabilities — so the sandbox can be strict.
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
r_seed_once "$SEED_CFG" "$CONFIG_FILE" "$SERVICE_USER" config
r_seed_once "$SEED_ENV" "$ENV_FILE" "$SERVICE_USER" "env file"
if [ "$R_SEEDED" = 1 ]; then
  echo "   !! Set FLEXBRIDGE_MQTT_PASSWORD in $ENV_FILE before relying on the bridge."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. flexbridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set FLEXBRIDGE_MQTT_PASSWORD if not seeded)"
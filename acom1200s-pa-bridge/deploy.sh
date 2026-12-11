#!/usr/bin/env bash
#
# Deploy acom1200s-pa-bridge (the ACOM 1200S PA bridge, binary `acom1200s-pa-bridge`) to a
# Raspberry Pi and install it as a hardened systemd service.
#
# acom1200s-pa-bridge is a serial bridge: it reads the ACOM 600S/1200S proprietary
# telemetry protocol over a USB-serial adapter (Prolific, vendor 067b) at
# 9600 8N1 and publishes canonical PA state to MQTT on the station three-plane
# topics (muehle/hf/pa/{meta,state,status,cmd}). It also subscribes to /cmd
# (set_mode, set_band). Because it opens /dev/tty* devices, the unit needs
# serial group membership, DeviceAllow rules, and a udev rule pinning the
# adapter's tty device to the dialout group — but can otherwise run under a
# strict sandbox (no PrivateDevices, since it needs the serial char devices).
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@192.168.1.139 ./deploy.sh   # shari
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: acom1200s-pa-bridge)
#   SERVICE_USER    system user to run as (default: acom1200s-pa-bridge)
#   SERIAL_GROUP    group owning serial   (default: dialout)
#   SERIAL_USB_VENDOR USB vendor id for the udev serial-group rule (default: 067b=Prolific; empty=skip)
#   INSTALL_DIR     remote install dir    (default: /opt/acom1200s-pa-bridge)
#   BINARY          binary name           (default: acom1200s-pa-bridge)
#
#   SERIAL_PORT     serial.port value        (default: /dev/serial/by-id/usb-Prolific_..._if00-port0)
#   AVG_TIME_MS     serial.avg_time_ms value (default: 1, the live value; 1 = no averaging)
#   LOCATION        location value           (default: bauwagen)  [published in /meta]
#   HOST_NAME       host value               (default: scmino)    [published in /meta]
#   DEVICE_MODEL    device.model value       (default: ACOM 1200S)
#   DEVICE_SERIAL   device.serial value      (default: empty -> bridge derives "acom-1200s")
#   DEVICE_LINK     device.link value        (default: serial)
#   LOG_LEVEL       log.level value          (default: info)
#   MQTT_BROKER     mqtt.broker value        (default: tcp://192.168.1.178:1883, the scmino station broker)
#   MQTT_SITE       mqtt.site                (default: muehle)
#   MQTT_STATION    mqtt.station             (default: hf)
#   MQTT_SLOT       mqtt.slot                (default: pa)
#   MQTT_USER       mqtt.user                (default: hf)
#   MQTT_PASSWORD   ACOM1200S_PA_BRIDGE_MQTT_PASSWORD (default: empty -> set on device)
#   DISCOVERY_PREFIX mqtt.discovery_prefix   (default: homeassistant)
#
# Configuration lives in a 0600 TOML file on the target
# (/etc/acom1200s-pa-bridge/config.toml); the MQTT password is NOT in the TOML — it is
# loaded from an EnvironmentFile (/etc/acom1200s-pa-bridge/acom1200s-pa-bridge.env, 0600) so it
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
SERVICE_NAME="${SERVICE_NAME:-acom1200s-pa-bridge}"
SERVICE_USER="${SERVICE_USER:-acom1200s-pa-bridge}"
SERIAL_GROUP="${SERIAL_GROUP:-dialout}"
# USB vendor id of the serial adapter. A udev rule forces matching tty devices
# into SERIAL_GROUP so the service user can always open them, regardless of the
# distro's default. Default 067b = Prolific (the ACOM's adapter). Set empty to
# skip installing the udev rule.
SERIAL_USB_VENDOR="${SERIAL_USB_VENDOR:-067b}"
INSTALL_DIR="${INSTALL_DIR:-/opt/acom1200s-pa-bridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/acom1200s-pa-bridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/acom1200s-pa-bridge.env}"
BINARY="${BINARY:-acom1200s-pa-bridge}"
PKG="./cmd/acom1200s-pa-bridge"

SERIAL_PORT="${SERIAL_PORT:-/dev/serial/by-id/usb-Prolific_Technology_Inc._USB-Serial_Controller_D-if00-port0}"
AVG_TIME_MS="${AVG_TIME_MS:-1}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
DEVICE_MODEL="${DEVICE_MODEL:-ACOM 1200S}"
DEVICE_SERIAL="${DEVICE_SERIAL:-}"
DEVICE_LINK="${DEVICE_LINK:-serial}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-pa}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
DISCOVERY_PREFIX="${DISCOVERY_PREFIX:-homeassistant}"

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
  echo "# acom1200s-pa-bridge configuration. Sensitive values are NOT here — the MQTT"
  echo "# password lives in the EnvironmentFile (acom1200s-pa-bridge.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "host = \"$(toml_escape "$HOST_NAME")\""
  echo ""
  echo "[serial]"
  echo "# Prolific USB-serial adapter (vendor 067b). The udev rule pins this tty"
  echo "# to the dialout group so the service user can always open it."
  echo "port        = \"$(toml_escape "$SERIAL_PORT")\""
  echo "avg_time_ms = ${AVG_TIME_MS}"
  echo ""
  echo "[device]"
  echo "# The ACOM serial protocol reports no serial number; device.serial is a"
  echo "# stable configured id (left empty -> bridge derives \"acom-1200s\")."
  echo "model  = \"$(toml_escape "$DEVICE_MODEL")\""
  echo "serial = \"$(toml_escape "$DEVICE_SERIAL")\""
  echo "link   = \"$(toml_escape "$DEVICE_LINK")\""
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
  echo "# password is loaded from ACOM1200S_PA_BRIDGE_MQTT_PASSWORD in acom1200s-pa-bridge.env, not here."
  echo "password         = \"\""
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
} > "$SEED_CONFIG"

{
  echo "# acom1200s-pa-bridge EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the password."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "ACOM1200S_PA_BRIDGE_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# ACOM1200S_PA_BRIDGE_MQTT_PASSWORD=\"...\"   # set on the device (copy from another hf service config)"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=ACOM 1200S PA to MQTT bridge (acom1200s-pa-bridge)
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
# Run as a dedicated unprivileged user...
User=${SERVICE_USER}
Group=${SERVICE_USER}
# ...that is a member of the serial group so it can open /dev/tty* devices.
SupplementaryGroups=${SERIAL_GROUP}
# systemd owns /etc/acom1200s-pa-bridge (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
StateDirectory=${SERVICE_NAME}

# Hardening. acom1200s-pa-bridge needs the serial char devices (no PrivateDevices) and
# outbound TCP to the MQTT broker — nothing else: no disk writes, no elevated
# capabilities, no inbound sockets.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
# NOTE: no PrivateDevices — the bridge must open /dev/ttyUSB* (the ACOM adapter).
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
# Resource ceilings. The station Pis (shari, scmino) each run many services; a single leaky/goroutine-spawning bridge with no limit could OOM the
# whole Pi and take the entire station down. 256M is generous for this small
# static binary (Go runtime + paho + serial); 64 tasks covers its few goroutines.
MemoryMax=256M
TasksMax=64
# Grant access to serial / USB-serial character devices under the sandbox.
DeviceAllow=char-ttyUSB rw
DeviceAllow=char-ttyACM rw
DeviceAllow=char-tty rw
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
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER SERIAL_GROUP SERIAL_USB_VENDOR CONFIG_DIR CONFIG_FILE ENV_FILE <<'REMOTE'
set -euo pipefail
SEED_CFG="/tmp/${SERVICE_NAME}.config.seed"
SEED_ENV="/tmp/${SERVICE_NAME}.env.seed"
# Always remove the transferred seeds (the env one carries the secret) when done.
trap 'rm -f "$SEED_CFG" "$SEED_ENV"' EXIT
r_ensure_user "$SERVICE_USER"
# Make sure the serial group exists and the service user is a member of it.
r_ensure_group_member "$SERIAL_GROUP" "$SERVICE_USER"
# Install a udev rule so the USB-serial adapter is owned by SERIAL_GROUP. The
# ACOM uses a Prolific adapter (vendor 067b); some distros assign its tty device
# to a group the service user isn't in, which would deny access — this pins it.
if [ -n "$SERIAL_USB_VENDOR" ]; then
  printf 'SUBSYSTEM=="tty", SUBSYSTEMS=="usb", ATTRS{idVendor}=="%s", GROUP="%s", MODE="0660"\n' \
    "$SERIAL_USB_VENDOR" "$SERIAL_GROUP" | sudo tee /etc/udev/rules.d/99-acom1200s-pa-bridge-serial.rules >/dev/null
  sudo udevadm control --reload-rules
  sudo udevadm trigger --subsystem-match=tty
  echo "   installed udev rule: Prolific/vendor $SERIAL_USB_VENDOR tty -> group $SERIAL_GROUP."
fi
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED_CFG" "$CONFIG_FILE" "$SERVICE_USER" config
r_seed_once "$SEED_ENV" "$ENV_FILE" "$SERVICE_USER" "env file"
if [ "$R_SEEDED" = 1 ]; then
  echo "   !! Set ACOM1200S_PA_BRIDGE_MQTT_PASSWORD in $ENV_FILE before relying on the bridge."
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. acom1200s-pa-bridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set ACOM1200S_PA_BRIDGE_MQTT_PASSWORD if not seeded)"
echo "   Topics:  muehle/hf/pa/{meta,state,status,cmd}"
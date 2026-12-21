#!/usr/bin/env bash
#
# Deploy ultrabridge to a Raspberry Pi and install it as a systemd service.
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@192.168.1.139 HOST_NAME=shari ./deploy.sh
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: ultrabridge)
#   SERVICE_USER    system user to run as (default: ultrabridge)
#   SERIAL_GROUP    group owning serial   (default: dialout)
#   SERIAL_USB_VENDOR USB vendor id for the udev serial-group rule (default: 0403=FTDI; empty=skip)
#   INSTALL_DIR     remote install dir    (default: /opt/ultrabridge)
#   BINARY          binary name           (default: ultrabridge)
#
#   HTTP_ADDR       http_addr  value        (default: 0.0.0.0:8080)
#   SERIAL_PORT     serial_port value        (default: empty -> mock)
#   BAUD            baud  value              (default: 19200)
#   LOCATION        location value           (default: bauwagen)  [published in /meta]
#   HOST_NAME       host value               (default: scmino)    [published in /meta]
#   MQTT_BROKER     mqtt.broker value        (default: tcp://127.0.0.1:1883, the station broker on scmino)
#   MQTT_SITE       mqtt.site                (default: empty)
#   MQTT_STATION    mqtt.station             (default: empty)
#   MQTT_SLOT       mqtt.slot                (default: ant-ctrl, the canonical role)
#   MQTT_USER       mqtt.user                (default: empty)
#   MQTT_PASSWORD   mqtt.password            (default: empty)
#
# Configuration (including the MQTT password) lives in a single 0600 TOML file
# on the target, NOT in the systemd unit or process command line. The file is
# SEEDED ONCE on first deploy from the variables above; subsequent deploys leave
# the on-device file untouched so the Pi owns its own settings. To change a
# setting after the first deploy, edit the file on the device (or delete it and
# redeploy to re-seed).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-ultrabridge}"
SERVICE_USER="${SERVICE_USER:-ultrabridge}"
SERIAL_GROUP="${SERIAL_GROUP:-dialout}"
# USB vendor id of the serial adapter. A udev rule forces matching tty devices
# into SERIAL_GROUP so the service user can always open them, regardless of the
# distro's default (e.g. Raspberry Pi OS uses dialout, some images use plugdev).
# Default 0403 = FTDI. Set empty to skip installing the udev rule.
SERIAL_USB_VENDOR="${SERIAL_USB_VENDOR:-0403}"
INSTALL_DIR="${INSTALL_DIR:-/opt/ultrabridge}"
CONFIG_DIR="${CONFIG_DIR:-/etc/ultrabridge}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
BINARY="${BINARY:-ultrabridge}"
PKG="./cmd/ultrabridge"

HTTP_ADDR="${HTTP_ADDR:-0.0.0.0:8080}"
SERIAL_PORT="${SERIAL_PORT:-}"
BAUD="${BAUD:-19200}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
MQTT_BROKER="${MQTT_BROKER:-tcp://127.0.0.1:1883}"
MQTT_SITE="${MQTT_SITE:-}"
MQTT_STATION="${MQTT_STATION:-}"
MQTT_SLOT="${MQTT_SLOT:-ant-ctrl}"
MQTT_USER="${MQTT_USER:-}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
# Written with umask 077 so the local temp copy is never world-readable.
deploy_tmpfile SEED_CONFIG
{
  echo "# ultrabridge configuration. Contains the MQTT password -- keep this file 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo "http_addr   = \"$(toml_escape "$HTTP_ADDR")\""
  echo "serial_port = \"$(toml_escape "$SERIAL_PORT")\""
  echo "baud        = ${BAUD}"
  echo "# Deployment identity, published in /meta (integration model §3)."
  echo "location    = \"$(toml_escape "$LOCATION")\""
  echo "host        = \"$(toml_escape "$HOST_NAME")\""
  echo "# Retract latch (retract.json) survives restarts here (systemd StateDirectory)."
  echo "state_dir   = \"/var/lib/ultrabridge\""
  echo ""
  echo "[mqtt]"
  echo "broker           = \"$(toml_escape "$MQTT_BROKER")\""
  echo '# client_id defaults to "<site>-<station>-<slot>" (model §8).'
  echo "site             = \"$(toml_escape "$MQTT_SITE")\""
  echo "station          = \"$(toml_escape "$MQTT_STATION")\""
  echo "slot             = \"$(toml_escape "$MQTT_SLOT")\""
  echo "discovery_prefix = \"homeassistant\""
  echo "# Legacy embedded HA discovery is OFF by default; the standalone hadiscovery"
  echo "# consumer renders discovery from this bridge's expose block in /meta (model §9)."
  echo "publish_ha_discovery = false"
  echo "# Antenna-mode lock: storm/maintenance on this slot refuse element extends and"
  echo "# retract the Ultrabeam (no retained state = unlocked). \"\" disables."
  echo "ant_mode_slot    = \"ant-mode\""
  echo "user             = \"$(toml_escape "$MQTT_USER")\""
  echo "password         = \"$(toml_escape "$MQTT_PASSWORD")\""
} > "$SEED_CONFIG"

# --- build for the Pi (Linux arm64) ----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=UltraBeam antenna controller (ultrabridge)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# All settings (including the MQTT password) come from the config file, so no
# secrets appear on the command line / in the unit.
ExecStart=${INSTALL_DIR}/${BINARY} -config ${CONFIG_FILE}
Restart=on-failure
RestartSec=5
# Run as a dedicated unprivileged user...
User=${SERVICE_USER}
Group=${SERVICE_USER}
# ...that is a member of the serial group so it can open /dev/tty* devices.
SupplementaryGroups=${SERIAL_GROUP}
# systemd manages /etc/ultrabridge (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
# /var/lib/ultrabridge holds the retract latch (retract.json): the RCU-06
# cannot report a retract, and the latch must survive a bridge restart.
StateDirectory=${SERVICE_NAME}
StateDirectoryMode=0700
# Hardening. Its only file writes go to the StateDirectory above (retract.json),
# which stays writable under ProtectSystem=strict; /dev is not made read-only.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
# Grant access to serial/USB-serial character devices under the sandbox.
DeviceAllow=char-ttyUSB rw
DeviceAllow=char-ttyACM rw
DeviceAllow=char-tty rw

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
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER SERIAL_GROUP SERIAL_USB_VENDOR CONFIG_DIR CONFIG_FILE <<'REMOTE'
set -euo pipefail
SEED="/tmp/${SERVICE_NAME}.config.seed"
# Always remove the transferred seed (with its secret) when we're done.
trap 'rm -f "$SEED"' EXIT
r_ensure_user "$SERVICE_USER"
# Make sure the serial group exists and the service user is a member of it.
r_ensure_group_member "$SERIAL_GROUP" "$SERVICE_USER"
# Install a udev rule so the USB-serial adapter is owned by SERIAL_GROUP. Some
# distros assign FTDI tty devices to plugdev (not dialout) by default, which
# would deny the service user access; this pins the group to match. It also
# tells ModemManager (running on scmino) never to probe the RCU-06 port.
if [ -n "$SERIAL_USB_VENDOR" ]; then
  printf 'SUBSYSTEM=="tty", SUBSYSTEMS=="usb", ATTRS{idVendor}=="%s", GROUP="%s", MODE="0660", ENV{ID_MM_DEVICE_IGNORE}="1"\n' \
    "$SERIAL_USB_VENDOR" "$SERIAL_GROUP" | sudo tee /etc/udev/rules.d/99-ultrabridge-serial.rules >/dev/null
  sudo udevadm control --reload-rules
  sudo udevadm trigger --subsystem-match=tty
  echo "   installed udev rule: FTDI/vendor $SERIAL_USB_VENDOR tty -> group $SERIAL_GROUP."
fi
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED" "$CONFIG_FILE" "$SERVICE_USER" config
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. ultrabridge deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Web UI:  http://${SSH_HOST##*@}:${HTTP_ADDR##*:}/"

#!/usr/bin/env bash
#
# Deploy antennaselect to a Raspberry Pi and install it as a systemd service.
#
# antennaselect is the HF antenna-selection reconciler (integration model §5, §7.1):
# pure logic over MQTT — no serial device, no HTTP server. It subscribes to radio /
# station / switch / operator state and emits intent to ant-switch (and the
# controller band-follow). See docs/antenna-select-mqtt-api.md.
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@192.168.1.139 ./deploy.sh   # shari
#
# Configurable via environment variables (with defaults):
#   SSH_HOST          SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER          SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME      systemd service name  (default: antenna-select)
#   SERVICE_USER      system user to run as (default: antenna-select)
#   INSTALL_DIR       remote install dir    (default: /opt/antenna-select)
#   BINARY            binary name           (default: antennaselect)
#
#   MQTT_BROKER       mqtt.broker     value (default: tcp://192.168.1.178:1883, the scmino station broker)
#   MQTT_SITE         mqtt.site       value (default: muehle)
#   MQTT_STATION      mqtt.station    value (default: hf)
#   MQTT_SLOT         mqtt.slot       value (default: antenna-select)
#   MQTT_USER         mqtt.user      value (default: hf)
#   MQTT_PASSWORD     mqtt.password  value (default: empty -> auto-pulled on-device
#                     from an existing hf service env, so a re-seed is self-sufficient)
#   LOCATION          location       value (default: bauwagen)  [published in /meta]
#   HOST_NAME         host           value (default: scmino)     [published in /meta]
#   BAND_FOLLOW_RESOURCE  band_follow.resource (default: ultrabeam; empty disables)
#   BAND_FOLLOW_SLOT      band_follow.slot     (default: ant-ctrl)
#   PA_FOLLOW_ENABLED     pa_follow.enabled   (default: true; set false to disable)
#   PA_FOLLOW_SLOT        pa_follow.slot       (default: pa)
#   TUNER_FOLLOW_ENABLED  tuner_follow.enabled  (default: true; set false to disable)
#   TUNER_FOLLOW_SLOT     tuner_follow.slot     (default: tuner)
#   TUNER_FOLLOW_RESOURCE tuner_follow.resource (default: fan-dipole)
#   TUNER_FOLLOW_RESOURCES tuner_follow.resources (default: vertical; comma-separated, "" = none)
#   TUNER_FOLLOW_ATU_BANDS tuner_follow.atu_bands (default: 30m,60m,80m,160m; comma-separated)
#   TUNER_FOLLOW_RESOURCE_BANDS tuner_follow.resource_bands.<TUNER_FOLLOW_RESOURCE>
#                         (default: 30m,40m,60m,80m,160m; comma-separated, "" = use atu_bands)
#   IDLE_TIMEOUT_MINUTES  idle.timeout_minutes (default: 30)
#   IDLE_HOLD_SLOTS       idle.hold_slots (default: recorder,auto-op = bmrec's HF lab and 75auto; comma-separated, "" = none)
#
# Configuration (including the MQTT password) lives in a single 0600 TOML file
# on the target, NOT in the systemd unit or process command line. The file is
# SEEDED ONCE on first deploy from the variables above plus the baked antenna
# arrangement (wiring_map / band_policy, which reflect the Mühle HF station as
# wired at deploy time); subsequent deploys leave the on-device file untouched so
# the Pi owns its own settings. To change a setting after the first deploy, edit
# the file on the device (or delete it and redeploy to re-seed).
#
# When MQTT_PASSWORD is not supplied, the seed is written with an empty password
# and the remote install step pulls the shared hf MQTT password from an existing
# station service env ON THE DEVICE and injects it into the seed before
# installing — so the password never leaves the Pi and a re-seed is self-sufficient.
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-antenna-select}"
SERVICE_USER="${SERVICE_USER:-antenna-select}"
INSTALL_DIR="${INSTALL_DIR:-/opt/antenna-select}"
CONFIG_DIR="${CONFIG_DIR:-/etc/antenna-select}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
BINARY="${BINARY:-antennaselect}"
PKG="./cmd/antennaselect"

MQTT_BROKER="${MQTT_BROKER:-tcp://192.168.1.178:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-antenna-select}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
LOCATION="${LOCATION:-bauwagen}"
HOST_NAME="${HOST_NAME:-scmino}"
BAND_FOLLOW_RESOURCE="${BAND_FOLLOW_RESOURCE:-ultrabeam}"
BAND_FOLLOW_SLOT="${BAND_FOLLOW_SLOT:-ant-ctrl}"
PA_FOLLOW_ENABLED="${PA_FOLLOW_ENABLED:-true}"
PA_FOLLOW_SLOT="${PA_FOLLOW_SLOT:-pa}"
TUNER_FOLLOW_ENABLED="${TUNER_FOLLOW_ENABLED:-true}"
TUNER_FOLLOW_SLOT="${TUNER_FOLLOW_SLOT:-tuner}"
TUNER_FOLLOW_RESOURCE="${TUNER_FOLLOW_RESOURCE:-fan-dipole}"
TUNER_FOLLOW_RESOURCES="${TUNER_FOLLOW_RESOURCES-vertical}"
TUNER_FOLLOW_ATU_BANDS="${TUNER_FOLLOW_ATU_BANDS:-30m,60m,80m,160m}"
TUNER_FOLLOW_RESOURCE_BANDS="${TUNER_FOLLOW_RESOURCE_BANDS-30m,40m,60m,80m,160m}"
IDLE_TIMEOUT_MINUTES="${IDLE_TIMEOUT_MINUTES:-30}"
IDLE_HOLD_SLOTS="${IDLE_HOLD_SLOTS-recorder,auto-op}"

# Render a comma-separated list as a TOML string array (["30m", "60m", "160m"]).
csv_toml() {
  local out="[" first=1 band
  IFS=',' read -ra _bands <<<"$1"
  for band in "${_bands[@]}"; do
    band="$(echo "$band" | xargs)"  # trim whitespace
    [[ -z "$band" ]] && continue
    if [[ $first -eq 1 ]]; then first=0; else out+=", "; fi
    out+="\"$(toml_escape "$band")\""
  done
  out+="]"
  printf '%s' "$out"
}

# hold_slots_toml renders IDLE_HOLD_SLOTS (comma-separated) as a TOML string array.
hold_slots_toml() {
  local out="[" first=1 slot
  IFS=',' read -ra _slots <<<"$IDLE_HOLD_SLOTS"
  for slot in "${_slots[@]}"; do
    slot="$(echo "$slot" | xargs)"  # trim whitespace
    [[ -z "$slot" ]] && continue
    if [[ $first -eq 1 ]]; then first=0; else out+=", "; fi
    out+="\"$(toml_escape "$slot")\""
  done
  out+="]"
  printf '%s' "$out"
}

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
# Written with umask 077 so the local temp copy is never world-readable.
deploy_tmpfile SEED_CONFIG
{
  echo "# antennaselect configuration. Contains the MQTT password -- keep this file 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo "# The antenna arrangement (wiring_map, band_policy) reflects the Mühle HF"
  echo "# station as wired at deploy time; edit here if the physical setup changes."
  echo "# The priority ladder is fixed in code (integration model §5); not configured."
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
  echo "[wiring_map]"
  echo "port1 = \"dummy-load\""
  echo "port3 = \"vertical\"       # 40 m vertical (passive)"
  echo "port4 = \"ultrabeam\"      # Ultrabeam -- controlled by the ant-ctrl slot"
  echo "port6 = \"fan-dipole\"     # 80/40 fan dipole on the HF mast (passive)"
  echo "off   = \"grounded\""
  echo ""
  echo "[band_policy]"
  echo "# Unmatched bands (incl. 160m -- no resonant antenna) route to fallback."
  echo "# 30/60/80/160m on the fan dipole, and 30m on the vertical, are non-resonant -- the"
  echo "# ATU is engaged in-line for those bands by [tuner_follow] (model §7.1, §10 residual closed)."
  echo "fallback = \"fan-dipole\""
  echo ""
  echo "[band_policy.bands]"
  echo "ultrabeam  = [\"6m\", \"10m\", \"12m\", \"15m\", \"17m\", \"20m\"]"
  echo "vertical   = [\"30m\", \"40m\"]    # the 30 m (via the ATU) and 40 m default"
  echo "fan-dipole = [\"60m\", \"80m\"]"
  echo ""
  echo "[band_policy.alternates]"
  echo "# band -> other resources the operator may choose for that band (hf_console);"
  echo "# the choice is stored in /var/lib/antenna-select/band-choice.json."
  echo "30m = [\"fan-dipole\"]"
  echo "40m = [\"fan-dipole\"]"
  echo ""
  echo "[band_follow]"
  echo "# Controller map (model §4): drive slot to track radio freq while resource is"
  echo "# the selected antenna. Empty resource disables."
  echo "resource = \"$(toml_escape "$BAND_FOLLOW_RESOURCE")\""
  echo "slot     = \"$(toml_escape "$BAND_FOLLOW_SLOT")\""
  echo ""
  echo "[pa_follow]"
  echo "# PA band-follow (model §7.1 soft binding pa.set_band <- radio.band): pre-position"
  echo "# the ACOM to the radio's band so the amp (auto-bands by RF sense) doesn't trip on"
  echo "# the 1st TX on a new band. NOT gated on antenna selection (PA is always in the RF"
  echo "# path). No TX guard: hot-switch protection is hardware. Emit is NOT retained."
  echo "enabled = ${PA_FOLLOW_ENABLED}"
  echo "slot    = \"$(toml_escape "$PA_FOLLOW_SLOT")\""
  echo ""
  echo "[tuner_follow]"
  echo "# Tuner in-line follow (model §7.1 soft binding tuner.set_inline <- band_policy):"
  echo '# engage the ATU in-line when `resource` or one of `resources` is the selected antenna AND the band is in'
  echo "# atu_bands (the non-resonant bands); bypass otherwise. Gated on antenna selection"
  echo "# (the ATU only matters when its resource is in circuit). Emit is NOT retained."
  echo "enabled   = ${TUNER_FOLLOW_ENABLED}"
  echo "slot      = \"$(toml_escape "$TUNER_FOLLOW_SLOT")\""
  echo "resource  = \"$(toml_escape "$TUNER_FOLLOW_RESOURCE")\""
  echo "resources = $(csv_toml "$TUNER_FOLLOW_RESOURCES")"
  echo "atu_bands = $(csv_toml "$TUNER_FOLLOW_ATU_BANDS")"
  if [[ -n "$TUNER_FOLLOW_RESOURCE_BANDS" ]]; then
    echo "# Per-antenna replacement for atu_bands: the fan dipole needs the ATU on 40m,"
    echo "# the vertical does not (it keeps atu_bands)."
    echo "[tuner_follow.resource_bands]"
    echo "\"$(toml_escape "$TUNER_FOLLOW_RESOURCE")\" = $(csv_toml "$TUNER_FOLLOW_RESOURCE_BANDS")"
  fi
  echo ""
  echo "[idle]"
  echo "# Walk-away safety (model §10): after this many minutes with no radio activity"
  echo "# (a VFO/frequency change or a transmit), the reconciler grounds the antenna"
  echo "# (target = off). The switch's off position shorts the open ports to ground."
  echo "timeout_minutes = ${IDLE_TIMEOUT_MINUTES}"
  echo "# Receive-only consumers that hold the station in use while live (expiring"
  echo "# /state.station_hold): bmrec's HF lab publishes on muehle/hf/recorder, and"
  echo "# 75auto on muehle/hf/auto-op while a session connects or runs."
  echo "hold_slots = $(hold_slots_toml)"
} > "$SEED_CONFIG"

# --- build for the Pi (Linux arm64) ----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=HF antenna-selection reconciler (antennaselect)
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
# systemd manages /etc/antenna-select (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
# systemd manages /var/lib/antenna-select (the operator's per-band antenna choice,
# band-choice.json; config state_dir).
StateDirectory=${SERVICE_NAME}
# Hardening. No serial/USB devices and no HTTP server, so no DeviceAllow /
# SupplementaryGroups / port binding is needed. Its only file writes go to the
# StateDirectory above, which stays writable under ProtectSystem=strict.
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
echo ">> Done. antennaselect deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:   ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config: ssh ${SSH_TARGET} 'sudo -e ${CONFIG_FILE}'"
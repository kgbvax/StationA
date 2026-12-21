#!/usr/bin/env bash
#
# Deploy powerseq (binary `powerseq`, the station startup/shutdown sequencer) to
# a Raspberry Pi and install it as a hardened systemd service.
#
# powerseq is a logic slot (no device) implementing the integration-model
# `sequencer` role. It subscribes the /status of the power-distribution and HF
# slots (and hf/pa/state) and, on the operator one-button /cmd (start|stop, NOT
# retained), runs an ordered startup/shutdown over those slots' retained /cmd
# with delays and liveness confirmations (muehle/hf/power-seq). It is
# network-only (MQTT broker client) — no serial devices — so the unit runs under
# the strictest sandbox (PrivateDevices=true) with only AF_INET/AF_INET6.
#
# Usage:
#   ./deploy.sh                       # deploy to default host "scmino"
#   SSH_HOST=io@192.168.1.139 ./deploy.sh   # shari (former host, disabled there)
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino; address it by name, the IP changes with Tailscale)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: powerseq)
#   SERVICE_USER    system user to run as (default: powerseq)
#   INSTALL_DIR     remote install dir    (default: /opt/powerseq)
#   BINARY          binary name           (default: powerseq)
#
#   HOST_NAME       host value            (default: scmino)    [published in /meta]
#   LOCATION        location value        (default: bauwagen)  [published in /meta]
#   LOG_LEVEL       log.level value       (default: info)
#   MQTT_BROKER     mqtt.broker value     (default: tcp://127.0.0.1:1883)
#   MQTT_SITE       mqtt.site             (default: muehle)
#   MQTT_STATION    mqtt.station           (default: hf)
#   MQTT_SLOT       mqtt.slot             (default: power-seq)
#   MQTT_USER       mqtt.user             (default: hf)
#   MQTT_PASSWORD   POWERSEQ_MQTT_PASSWORD (default: empty -> set on device)
#   NETWORK_DELAY_S  timing.network_delay_s  (default: 30)
#   STEP_TIMEOUT_S   timing.step_timeout_s   (default: 120)
#   SHUTDOWN_STAGGER_S timing.shutdown_stagger_s (default: 2)
#
# Configuration lives in a 0600 TOML file on the target
# (/etc/powerseq/config.toml); the MQTT password is NOT in the TOML — it is
# loaded from an EnvironmentFile (/etc/powerseq/powerseq.env, 0600) so it never
# appears in the unit file or process command line. Both files are SEEDED ONCE
# on first deploy from the variables above; subsequent deploys leave the
# on-device files untouched so the Pi owns its own settings. To change a setting
# after the first deploy, edit the file on the device (or delete it and
# redeploy to re-seed).
#
# Exception — config migrations: when a release needs a new config section,
# migrate-config.sh adds it to the existing on-device config.toml in place
# (idempotent; an up-to-date file is left untouched; applied migrations leave a
# `# migrated: N` line at the top so a removed section is not re-added). A
# migrated file is backed up first (config.toml.pre-migrate-<timestamp>) and
# validated with the NEW binary (`powerseq -check`) before the service is stopped; a migration
# that does not validate is rolled back and the deploy aborts with the old
# service still running.
#   SHUTDOWN_MINUTES  [idle] shutdown_minutes the idle-shutdown migration adds
#                     (default: 120)
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-powerseq}"
SERVICE_USER="${SERVICE_USER:-powerseq}"
INSTALL_DIR="${INSTALL_DIR:-/opt/powerseq}"
CONFIG_DIR="${CONFIG_DIR:-/etc/powerseq}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
ENV_FILE="${ENV_FILE:-${CONFIG_DIR}/powerseq.env}"
BINARY="${BINARY:-powerseq}"
PKG="./cmd/powerseq"

HOST_NAME="${HOST_NAME:-scmino}"
LOCATION="${LOCATION:-bauwagen}"
LOG_LEVEL="${LOG_LEVEL:-info}"
MQTT_BROKER="${MQTT_BROKER:-tcp://127.0.0.1:1883}"
MQTT_SITE="${MQTT_SITE:-muehle}"
MQTT_STATION="${MQTT_STATION:-hf}"
MQTT_SLOT="${MQTT_SLOT:-power-seq}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
NETWORK_DELAY_S="${NETWORK_DELAY_S:-30}"
STEP_TIMEOUT_S="${STEP_TIMEOUT_S:-120}"
SHUTDOWN_STAGGER_S="${SHUTDOWN_STAGGER_S:-2}"
SHUTDOWN_MINUTES="${SHUTDOWN_MINUTES:-120}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
deploy_tmpfile SEED_CONFIG
deploy_tmpfile SEED_ENV
{
  echo "# powerseq configuration. Sensitive values are NOT here — the MQTT"
  echo "# password lives in the EnvironmentFile (powerseq.env). Keep both 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change settings."
  echo ""
  echo "host = \"$(toml_escape "$HOST_NAME")\""
  echo "location = \"$(toml_escape "$LOCATION")\""
  echo "# The sequencer phase survives restarts in this file (StateDirectory of the unit)."
  echo "# state_file = \"/var/lib/powerseq/state.json\"   # default; \"\" = off (restart = idle)"
  echo ""
  echo "[mqtt]"
  echo "broker           = \"$(toml_escape "$MQTT_BROKER")\""
  echo '# client_id defaults to "<site>-<station>-<slot>" (model §8) when empty.'
  echo "client_id        = \"\""
  echo "site             = \"$(toml_escape "$MQTT_SITE")\""
  echo "station          = \"$(toml_escape "$MQTT_STATION")\""
  echo "slot             = \"$(toml_escape "$MQTT_SLOT")\""
  echo "# Home Assistant discovery is rendered by the standalone hadiscovery consumer"
  echo "# from this slot's expose block in /meta (model §9) — no embedded discovery."
  echo "user             = \"$(toml_escape "$MQTT_USER")\""
  echo "# password is loaded from POWERSEQ_MQTT_PASSWORD in the EnvironmentFile, not here."
  echo "password         = \"\""
  echo ""
  echo "[timing]"
  echo "network_delay_s    = ${NETWORK_DELAY_S}"
  echo "step_timeout_s     = ${STEP_TIMEOUT_S}"
  echo "shutdown_stagger_s = ${SHUTDOWN_STAGGER_S}"
  echo "poll_interval_ms   = 200"
  echo ""
  echo "[log]"
  echo "level = \"$(toml_escape "$LOG_LEVEL")\""
} > "$SEED_CONFIG"

{
  echo "# powerseq EnvironmentFile (read by the systemd unit). Keep 0600."
  echo "# Seeded by deploy.sh on first deploy; edit here to change the password."
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "POWERSEQ_MQTT_PASSWORD=\"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# POWERSEQ_MQTT_PASSWORD=\"...\"   # set on the device (copy from another hf service config)"
  fi
} > "$SEED_ENV"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=Station startup/shutdown sequencer (powerseq)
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
ConfigurationDirectory=${SERVICE_NAME}
# /var/lib/${SERVICE_NAME} (owned by ${SERVICE_USER}): state.json keeps the
# sequencer phase across restarts (config key state_file).
StateDirectory=${SERVICE_NAME}

# Hardening. powerseq is network-only: it talks to the MQTT broker. No serial
# devices, no elevated capabilities, and the only disk write is the state file
# in the StateDirectory. PrivateDevices is therefore safe (unlike the serial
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
# Resource ceilings. The station Pis (shari, scmino) each run many station
# services; a leaky service with no limit could OOM the whole Pi and take the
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
deploy_scp "$SEED_CONFIG" "${SERVICE_NAME}.config.seed"
deploy_scp "$SEED_ENV" "${SERVICE_NAME}.env.seed"
deploy_scp migrate-config.sh "${SERVICE_NAME}.migrate-config.sh"

# --- install remotely -------------------------------------------------------
echo ">> Installing on ${SSH_TARGET}..."
deploy_remote INSTALL_DIR BINARY SERVICE_NAME SERVICE_USER CONFIG_DIR CONFIG_FILE ENV_FILE SHUTDOWN_MINUTES <<'REMOTE'
set -euo pipefail
SEED_CFG="/tmp/${SERVICE_NAME}.config.seed"
SEED_ENV="/tmp/${SERVICE_NAME}.env.seed"
MIGRATE="/tmp/${SERVICE_NAME}.migrate-config.sh"
NEW_BIN="/tmp/${BINARY}.new"
trap 'rm -f "$SEED_CFG" "$SEED_ENV" "$MIGRATE"' EXIT
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED_CFG" "$CONFIG_FILE" "$SERVICE_USER" config
r_seed_once "$SEED_ENV" "$ENV_FILE" "$SERVICE_USER" "env file"
if [ "$R_SEEDED" = 1 ]; then
  echo "   !! Set POWERSEQ_MQTT_PASSWORD in $ENV_FILE before relying on the service."
fi
# Config migrations (see header). Runs before the service is stopped, so a
# failed migration leaves the old service running on the old config.
chmod 755 "$NEW_BIN"
BACKUP="${CONFIG_FILE}.pre-migrate-$(date +%Y%m%d-%H%M%S)"
sudo cp -p "$CONFIG_FILE" "$BACKUP"
sudo SHUTDOWN_MINUTES="$SHUTDOWN_MINUTES" bash "$MIGRATE" "$CONFIG_FILE"
if sudo cmp -s "$CONFIG_FILE" "$BACKUP"; then
  sudo rm -f "$BACKUP"
  if ! sudo "$NEW_BIN" -check -config "$CONFIG_FILE"; then
    echo "   !! $CONFIG_FILE does not validate with the new binary (not a migration issue) -- fix it on the device."
  fi
else
  echo "   config migrated; backup at $BACKUP"
  if ! sudo "$NEW_BIN" -check -config "$CONFIG_FILE"; then
    sudo cp -p "$BACKUP" "$CONFIG_FILE"
    echo "   !! migrated config does not validate -- restored $BACKUP, deploy aborted (service untouched)." >&2
    exit 1
  fi
fi
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
r_enable_restart "$SERVICE_NAME"
REMOTE

echo ""
echo ">> Done. powerseq deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
echo "   Secret:  ${ENV_FILE}  (set POWERSEQ_MQTT_PASSWORD if not seeded)"
echo "   Topics:  muehle/hf/power-seq/{meta,state,status,cmd}"
echo "   Start:   mosquitto_pub -h 127.0.0.1 -t 'muehle/hf/power-seq/cmd' -m '{\"action\":\"start\"}'"
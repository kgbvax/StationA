#!/usr/bin/env bash
#
# Deploy vhfcam-restream to scmino (Raspberry Pi CM5, scmino) and
# install it as a systemd service. It moved off shari on 2026-09-30.
#
# vhfcam-restream is an ffmpeg supervisor: it pulls the camera's RTSPS stream
# and pushes it to YouTube Live over RTMP, plus a LAN HLS preview (:8083).
# No serial device. Its only persistent disk writes are recordings of the
# preview, under the StateDirectory (/var/lib/vhfcam-restream/recordings) —
# the unit can run under a strict sandbox.
#
# Usage:
#   SOURCE_URL=... YT_STREAM_KEY=... ./deploy.sh
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: vhfcam-restream)
#   SERVICE_USER    system user to run as (default: vhfcam-restream)
#   INSTALL_DIR     remote install dir    (default: /opt/vhfcam-restream)
#   BINARY          binary name           (default: vhfcam-restream)
#
#   SOURCE_URL      source_url value      (default: empty -> placeholder, set on device)
#   SOURCE_HD_URL   source_hd_url value   (default: empty -> hd profile not configured)
#   QUALITY         quality value         (default: sd)
#   YT_URL          youtube_url value     (default: rtmp://a.rtmp.youtube.com/live2)
#   YT_STREAM_KEY   stream_key value      (default: empty -> placeholder, set on device)
#   FFMPEG_BIN      ffmpeg_bin value      (default: /usr/bin/ffmpeg)
#   LOG_LEVEL       log_level value       (default: info)
#
# Overlay (drawtext burn-in of station data; needs the station MQTT broker):
#   OVERLAY_ENABLED overlay.enabled value (default: false)
#   MQTT_BROKER     overlay.mqtt_broker   (default: tcp://scmino:1883)
#   MQTT_USER       overlay.mqtt_user     (default: hf)
#   MQTT_PASSWORD   overlay.mqtt_password (default: empty -> set on device)
#
# Sinks (which outputs run when the service is started):
#   YT_ENABLED      youtube_enabled value (default: false — the service
#                   starts at boot, so a fresh seed must not go live on YouTube)
#   PREVIEW_ENABLED preview.enabled value (default: true — local HLS preview
#                   at http://<scmino>:8083/, served by the built-in server)
#   PREVIEW_ADDR    preview.http_addr      (default: :8083)
#
#   ENABLED         install enabled+running? (default: true — the service
#                   starts at boot so the console's CAM tab works after a power
#                   cycle; ENABLED=false installs it disabled and stopped)
#
# Configuration lives in a single 0600 TOML file on the target
# (/etc/vhfcam-restream/config.toml). The RTSPS path token and the YouTube
# stream key are secrets and live in that file — never on any command line or
# in the unit file. The file is SEEDED ONCE on first deploy; subsequent deploys
# leave it untouched so the Pi owns its own settings. To change a setting after
# the first deploy, edit the file on the device (or delete it and redeploy to
# re-seed). A quality switch needs no redeploy: edit quality on the device and
# `sudo systemctl kill -s SIGHUP vhfcam-restream`.
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-vhfcam-restream}"
SERVICE_USER="${SERVICE_USER:-vhfcam-restream}"
INSTALL_DIR="${INSTALL_DIR:-/opt/vhfcam-restream}"
CONFIG_DIR="${CONFIG_DIR:-/etc/vhfcam-restream}"
CONFIG_FILE="${CONFIG_FILE:-${CONFIG_DIR}/config.toml}"
BINARY="${BINARY:-vhfcam-restream}"
PKG="./cmd/vhfcam-restream"

SOURCE_URL="${SOURCE_URL:-}"
SOURCE_HD_URL="${SOURCE_HD_URL:-}"
QUALITY="${QUALITY:-sd}"
YT_URL="${YT_URL:-rtmp://a.rtmp.youtube.com/live2}"
YT_STREAM_KEY="${YT_STREAM_KEY:-}"
FFMPEG_BIN="${FFMPEG_BIN:-/usr/bin/ffmpeg}"
LOG_LEVEL="${LOG_LEVEL:-info}"

OVERLAY_ENABLED="${OVERLAY_ENABLED:-false}"
MQTT_BROKER="${MQTT_BROKER:-tcp://scmino:1883}"
MQTT_USER="${MQTT_USER:-hf}"
MQTT_PASSWORD="${MQTT_PASSWORD:-}"
ENABLED="${ENABLED:-true}"

YT_ENABLED="${YT_ENABLED:-false}"
PREVIEW_ENABLED="${PREVIEW_ENABLED:-true}"
PREVIEW_ADDR="${PREVIEW_ADDR:-:8083}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
# Shared deploy mechanics: deploy_*, toml_escape, and the remote r_* steps.
source ../shared/deploy/lib.sh
deploy_ssh_target

# --- generate the seed config file (used only if none exists on target) -----
# Written with umask 077 so the local temp copy is never world-readable. The
# seed carries the secrets (source token, stream key) — that is the design: a
# single 0600 file, per docs/conventions/config-and-secrets.md §3.
deploy_tmpfile SEED_CONFIG
{
  echo "# vhfcam-restream configuration. Contains SECRETS (source tokens and"
  echo "# the YouTube stream key). Keep 0600. Seeded by deploy.sh on first"
  echo "# deploy; edit here to change settings."
  echo "# Camera sources (UniFi Protect RTSPS). quality picks the profile;"
  echo "# switch live with: sudo systemctl kill -s SIGHUP ${SERVICE_NAME}"
  echo "source_url    = \"$(toml_escape "$SOURCE_URL")\""
  echo "source_hd_url = \"$(toml_escape "$SOURCE_HD_URL")\""
  echo "quality       = \"$(toml_escape "$QUALITY")\""
  echo ""
  echo "# YouTube RTMP ingest."
  echo "youtube_url = \"$(toml_escape "$YT_URL")\""
  echo "stream_key  = \"$(toml_escape "$YT_STREAM_KEY")\""
  echo ""
  echo "# ffmpeg. The camera channels carry H.264 video plus AAC and Opus"
  echo "# audio tracks (and some SDP sessions expose Opus only — a"
  echo "# codec-selecting map fails there). Map the first audio track and"
  echo "# always transcode it to AAC: RTMP/FLV carries AAC only, and the"
  echo "# audio encode is negligible on the Pi. Video is copied."
  echo "ffmpeg_bin     = \"$(toml_escape "$FFMPEG_BIN")\""
  echo "rtsp_transport = \"tcp\""
  echo "video_map      = \"0:v:0\""
  echo "audio_map      = \"0:a:0\""
  echo "video_codec    = \"copy\""
  echo "audio_codec    = \"aac\""
  echo ""
  echo "# Supervision."
  echo "stall_timeout_s = 60"
  echo "restart_min_s   = 5"
  echo "restart_max_s   = 300"
  echo "stable_run_s    = 120"
  echo ""
  echo "# Sinks: which outputs run when the service is started. The YouTube"
  echo "# push and the local HLS preview (http://<scmino>:8083/) are"
  echo "# independent — either can be off without touching the other."
  echo "youtube_enabled = ${YT_ENABLED}"
  echo ""
  echo "log_level = \"$(toml_escape "$LOG_LEVEL")\""
  echo ""
  echo "[preview]"
  echo "enabled   = ${PREVIEW_ENABLED}"
  echo "http_addr = \"$(toml_escape "$PREVIEW_ADDR")\""
  echo "# dir / hls_time_s / hls_list_size keep the app defaults (tmpfs)."
  echo ""
  echo "# Operational-data overlay (drawtext burn-in): subscribes to the uhf"
  echo "# rotator/radio state snapshots and renders AZ/EL/freq/TX textfiles"
  echo "# under /run (tmpfs). enabled=false keeps the plain copy pipeline."
  echo "# The MQTT password is a secret — this whole file stays 0600."
  echo "[overlay]"
  echo "enabled       = ${OVERLAY_ENABLED}"
  echo "mqtt_broker   = \"$(toml_escape "$MQTT_BROKER")\""
  echo "mqtt_user     = \"$(toml_escape "$MQTT_USER")\""
  if [[ -n "$MQTT_PASSWORD" ]]; then
    echo "mqtt_password = \"$(toml_escape "$MQTT_PASSWORD")\""
  else
    echo "# mqtt_password = \"...\"   # set on the device (copy from another hf service)"
  fi
} > "$SEED_CONFIG"

# --- build for the Pi (Linux arm64) -----------------------------------------
deploy_build_go "$PKG"

# --- generate the systemd unit ---------------------------------------------
deploy_tmpfile UNIT_FILE
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=VHF cam to YouTube Live restreamer (vhfcam-restream)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# All settings — including the source tokens and the YouTube stream key — come
# from the 0600 config file. No secrets on the command line or in the unit.
ExecStart=${INSTALL_DIR}/${BINARY} -config ${CONFIG_FILE}
Restart=on-failure
RestartSec=5
User=${SERVICE_USER}
Group=${SERVICE_USER}
# systemd owns /etc/vhfcam-restream (created 0755, owned by the service user).
ConfigurationDirectory=${SERVICE_NAME}
# Writable state dir: preview recordings live in <state>/recordings.
StateDirectory=${SERVICE_NAME}
# Overlay textfiles live on tmpfs under /run (drawtext reads them each frame);
# RuntimeDirectory creates it owned by the service user, ReadWritePaths opens
# it inside the ProtectSystem=strict sandbox.
RuntimeDirectory=${SERVICE_NAME}
ReadWritePaths=/var/lib/${SERVICE_NAME} /run/${SERVICE_NAME}

# Hardening. vhfcam-restream needs only outbound TCP (camera 7441 TLS/SRTP,
# YouTube 1935 RTMP), /usr/bin/ffmpeg and its state dir for recordings — no
# serial, no elevated capabilities — so the sandbox can be strict.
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
scp -q "$DEPLOY_OUT" "${SSH_TARGET}:/tmp/${BINARY}.new"
scp -q "$UNIT_FILE" "${SSH_TARGET}:/tmp/${SERVICE_NAME}.service"
# Transfer the seed to a restrictive temp path; the remote installs it only if
# no config exists yet, then removes the temp copy.
scp -q "$SEED_CONFIG" "${SSH_TARGET}:/tmp/${SERVICE_NAME}.config.seed"

# --- install remotely -------------------------------------------------------
echo ">> Installing on ${SSH_TARGET}..."
deploy_remote SERVICE_NAME SERVICE_USER INSTALL_DIR CONFIG_DIR CONFIG_FILE BINARY FFMPEG_BIN ENABLED <<'REMOTE'
set -euo pipefail
SEED_CFG="/tmp/${SERVICE_NAME}.config.seed"
trap 'rm -f "$SEED_CFG"' EXIT
# ffmpeg is the actual stream engine — refuse to install without it.
if ! command -v "$FFMPEG_BIN" >/dev/null 2>&1 && [ ! -x "$FFMPEG_BIN" ]; then
  echo "!! ffmpeg not found at '$FFMPEG_BIN' — apt install ffmpeg first." >&2
  exit 1
fi
r_ensure_user "$SERVICE_USER"
r_prepare_dirs "$INSTALL_DIR" "$CONFIG_DIR" "$SERVICE_USER"
r_seed_once "$SEED_CFG" "$CONFIG_FILE" "$SERVICE_USER" config
r_stop "$SERVICE_NAME"
r_install_binary "$BINARY" "$INSTALL_DIR"
r_install_unit "$SERVICE_NAME"
sudo systemctl daemon-reload
# Enabled by default: the unit starts at boot (ENABLED=false installs it
# disabled and stopped).
if [ "$ENABLED" = "true" ]; then
  sudo systemctl enable "${SERVICE_NAME}.service"
  sudo systemctl restart "${SERVICE_NAME}.service"
else
  sudo systemctl disable "${SERVICE_NAME}.service" 2>/dev/null || true
  sudo systemctl stop "${SERVICE_NAME}.service" 2>/dev/null || true
fi
echo "--- service status ---"
sudo systemctl --no-pager --full status "${SERVICE_NAME}.service" || true
REMOTE

echo ""
echo ">> Done. vhfcam-restream deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
if [ "$ENABLED" != "true" ]; then
  echo "   Service is DISABLED (not running, not started at boot). Enable it with:"
  echo "     sudo systemctl enable --now ${SERVICE_NAME}"
fi
echo "   Logs:    ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"
echo "   Config:  ${CONFIG_FILE}"
if [[ -z "$SOURCE_URL" || -z "$YT_STREAM_KEY" ]]; then
  echo "   !! Seed ran with placeholders — set source_url / stream_key in $CONFIG_FILE on the device."
fi

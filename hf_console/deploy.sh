#!/usr/bin/env bash
#
# Deploy hf_console as a web app on scmino (moved off shari 2026-10-02).
#
# This builds the Flutter web app and a tiny Go HTTP/WebSocket bridge, then
# installs them on the Raspberry Pi as a hardened systemd service.
#
# The browser cannot open raw TCP sockets, so the web build connects to the
# Go bridge via WebSocket (/mqtt); the bridge forwards bytes to the station
# MQTT broker on scmino:1883, not the HA broker .50: the
# console must keep its bus when the HA box or the house link is down
# (2026-10-31: .50 went off the network and the console showed LINK DOWN).
#
# Usage:
#   ./deploy.sh                       # deploy to default host scmino
#   SSH_HOST=io@scmino ./deploy.sh
#
# Configurable via environment variables (with defaults):
#   SSH_HOST        SSH target            (default: scmino)
#   SSH_USER        SSH user              (default: io)  [used only if SSH_HOST has no user@]
#   SERVICE_NAME    systemd service name  (default: hf-console-web)
#   SERVICE_USER    system user to run as (default: hfconsoleweb)
#   INSTALL_DIR     remote install dir    (default: /opt/hf-console-web)
#   HTTP_PORT       HTTP/WebSocket port   (default: 8091)
#   MQTT_BROKER     MQTT broker TCP addr  (default: scmino:1883, the scmino station broker)
#   TLS             auto | on | off       (default: auto = on when the host has the station
#                                          certificate in /etc/ssl/stationa, see ../pki/README.md)
#
# With TLS the port serves https:// (and wss:// on /mqtt) and redirects plain
# http:// requests on the same port. The certificate comes from the station CA
# on bunt (lego on the host renews it; the bridge reloads it without a restart).
#
set -euo pipefail

# --- configuration ----------------------------------------------------------
SSH_HOST="${SSH_HOST:-scmino}"
SSH_USER="${SSH_USER:-io}"
SERVICE_NAME="${SERVICE_NAME:-hf-console-web}"
SERVICE_USER="${SERVICE_USER:-hfconsoleweb}"
INSTALL_DIR="${INSTALL_DIR:-/opt/hf-console-web}"
HTTP_PORT="${HTTP_PORT:-8091}"
MQTT_BROKER="${MQTT_BROKER:-scmino:1883}"
TLS="${TLS:-auto}"
TLS_DIR="/etc/ssl/stationa"

# Allow "user@host" in SSH_HOST; otherwise prepend SSH_USER.
if [[ "$SSH_HOST" == *"@"* ]]; then
  SSH_TARGET="$SSH_HOST"
else
  SSH_TARGET="${SSH_USER}@${SSH_HOST}"
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

# --- build Flutter web ------------------------------------------------------
echo ">> Running prebuild gate..."
tool/prebuild.sh

echo ">> Building Flutter web..."
# --no-web-resources-cdn: CanvasKit comes from build/web/canvaskit/ on this
# server instead of www.gstatic.com, so a cold load needs no internet and gets
# the precompressed .gz. (The loader reads useLocalCanvasKit from the build
# config only; setting it in flutter_bootstrap.js has no effect.)
flutter build web --release --base-href / --no-web-resources-cdn
# No service worker (web/flutter_bootstrap.js); this one unregisters the
# worker older builds left in browsers.
cp tool/web/flutter_service_worker.js build/web/flutter_service_worker.js
# Debug symbols (*.symbols) are only for stack-trace decoding; the browser
# never loads them.
find build/web -name '*.symbols' -delete
# Precompress for the webbridge, which serves <file>.gz to browsers that accept
# gzip (main.dart.js 3.3 MB -> 0.95 MB, canvaskit.wasm 7.3 MB -> 2.9 MB).
# -n keeps the name and time out of the header, so an unchanged file gives the
# same .gz on every build.
echo ">> Precompressing static files..."
find build/web -type f \( -name '*.js' -o -name '*.wasm' -o -name '*.json' -o -name '*.mjs' \
  -o -name '*.ttf' -o -name '*.otf' -o -name '*.html' -o -name '*.css' -o -name '*.svg' \
  -o -name '*.geojson' -o -name '*.bin' -o -name 'NOTICES' \) -size +1k \
  -exec gzip -9 -n -k -f {} \;

# --- build Go bridge --------------------------------------------------------
echo ">> Building WebSocket bridge for linux/arm64..."
WEBBRIDGE_OUT="dist/hf-console-web-linux-arm64"
mkdir -p dist
(cd webbridge && GOWORK=off GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "../$WEBBRIDGE_OUT" .)
echo "   built $WEBBRIDGE_OUT"

# --- TLS -------------------------------------------------------------------
if [[ "$TLS" == "auto" ]]; then
  if ssh "$SSH_TARGET" "sudo test -s ${TLS_DIR}/fullchain.pem -a -s ${TLS_DIR}/key.pem"; then TLS=on; else TLS=off; fi
fi
TLS_ARGS=""
TLS_GROUP=""
SCHEME="http"
if [[ "$TLS" == "on" ]]; then
  TLS_ARGS=" -tls-cert ${TLS_DIR}/fullchain.pem -tls-key ${TLS_DIR}/key.pem"
  TLS_GROUP="SupplementaryGroups=stationa-tls"
  SCHEME="https"
fi
echo ">> TLS: ${TLS}"

# --- generate systemd unit --------------------------------------------------
UNIT_FILE="$(mktemp)"
cat > "$UNIT_FILE" <<EOF
[Unit]
Description=Mühle HF station console web channel (hf_console)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${INSTALL_DIR}/hf-console-web -listen 0.0.0.0:${HTTP_PORT} -mqtt-broker ${MQTT_BROKER} -web-root ${INSTALL_DIR}/build/web${TLS_ARGS}
Restart=on-failure
RestartSec=5

# Run as a dedicated unprivileged user (no login, no home).
User=${SERVICE_USER}
Group=${SERVICE_USER}
# Read access to the station certificate (key mode 0640, group stationa-tls).
${TLS_GROUP}

# Hardening. The service only needs inbound TCP for HTTP/WebSocket and outbound
# TCP to the MQTT broker. It needs no disk writes, no serial, no capabilities.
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
# Resource ceilings for a static web + proxy service.
MemoryMax=64M
TasksMax=32
StandardOutput=journal
StandardError=journal
SyslogIdentifier=${SERVICE_NAME}

[Install]
WantedBy=multi-user.target
EOF

# --- copy artifacts to the host ---------------------------------------------
echo ">> Copying files to ${SSH_TARGET}..."
scp "$WEBBRIDGE_OUT" "${SSH_TARGET}:/tmp/hf-console-web.new"
scp "$UNIT_FILE" "${SSH_TARGET}:/tmp/${SERVICE_NAME}.service"
# Prefer rsync for the static tree; fall back to scp -r if rsync is missing.
if command -v rsync >/dev/null 2>&1; then
  rsync -avz --delete build/web/ "${SSH_TARGET}:/tmp/hf-console-web-static/"
else
  ssh "$SSH_TARGET" "rm -rf /tmp/hf-console-web-static && mkdir -p /tmp/hf-console-web-static"
  scp -r build/web/* "${SSH_TARGET}:/tmp/hf-console-web-static/"
fi

# --- install remotely -------------------------------------------------------
echo ">> Installing on ${SSH_TARGET}..."
ssh "$SSH_TARGET" "INSTALL_DIR='${INSTALL_DIR}' SERVICE_NAME='${SERVICE_NAME}' SERVICE_USER='${SERVICE_USER}' HTTP_PORT='${HTTP_PORT}' bash -s" <<'REMOTE'
set -euo pipefail
# Create a dedicated system user/group if missing.
if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
  sudo useradd --system --no-create-home --shell /usr/sbin/nologin "$SERVICE_USER"
fi

sudo mkdir -p "$INSTALL_DIR"

sudo systemctl stop "${SERVICE_NAME}.service" 2>/dev/null || true

sudo mv "/tmp/hf-console-web.new" "${INSTALL_DIR}/hf-console-web"
sudo chmod 755 "${INSTALL_DIR}/hf-console-web"

sudo rm -rf "${INSTALL_DIR}/build"
sudo mkdir -p "${INSTALL_DIR}/build"
sudo mv "/tmp/hf-console-web-static" "${INSTALL_DIR}/build/web"

sudo mv "/tmp/${SERVICE_NAME}.service" "/etc/systemd/system/${SERVICE_NAME}.service"
sudo systemctl daemon-reload
sudo systemctl enable "${SERVICE_NAME}.service"
sudo systemctl restart "${SERVICE_NAME}.service"

echo "--- service status ---"
sudo systemctl --no-pager --full status "${SERVICE_NAME}.service" || true
REMOTE

WEB_URL="${SCHEME}://${SSH_HOST##*@}:${HTTP_PORT}/"
echo ""
echo ">> Done. hf_console web deployed to ${SSH_TARGET} as systemd service '${SERVICE_NAME}'."
echo "   Web UI: ${WEB_URL}"
echo "   Logs:   ssh ${SSH_TARGET} 'journalctl -u ${SERVICE_NAME} -f'"

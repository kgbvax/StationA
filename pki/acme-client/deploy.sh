#!/usr/bin/env bash
#
# Install an ACME client (lego) on a station host. lego gets a TLS certificate
# from the station CA on bunt with the TLS-ALPN-01 challenge, and a daily
# systemd timer renews it. See ../README.md.
#
# lego 4.9 needs an account email; step-ca never sends mail, so a placeholder
# address on the station domain is enough.
#
# TLS-ALPN-01: the CA connects to port 443 of the host. lego listens there only
# for the few seconds of a challenge, so port 443 must be free on the host.
# HTTP-01 is not used because stationportal holds port 80 on scmino.
#
# The certificate goes to /etc/ssl/stationa/{fullchain.pem,key.pem}, group
# stationa-tls, key mode 0640. A service reads it when its user is in that group
# (systemd SupplementaryGroups=stationa-tls). hf-console-web reloads the files by
# itself; units in RELOAD_UNITS are restarted after each renewal.
#
# Usage:
#   ./deploy.sh                                 # scmino, scmino.kgbvax.net + scmino
#   SSH_HOST=io@scmino DOMAINS="scmino.kgbvax.net scmino" ./deploy.sh
#
# Configurable via environment variables (with defaults):
#   SSH_HOST      SSH target      (default: io@scmino)
#   DOMAINS       names on the certificate, first = file name in lego's store
#                                 (default: "scmino.kgbvax.net scmino")
#   RELOAD_UNITS  units to restart after a renewal (default: empty)
#   CA_URL        ACME directory  (default: https://bunt.kgbvax.net/acme/acme/directory)
#
set -euo pipefail

SSH_HOST="${SSH_HOST:-io@scmino}"
DOMAINS="${DOMAINS:-scmino.kgbvax.net scmino}"
RELOAD_UNITS="${RELOAD_UNITS:-}"
CA_URL="${CA_URL:-https://bunt.kgbvax.net/acme/acme/directory}"
# Root fingerprint of "kgbvax Internal CA Root CA" (step-ca on bunt, 2026-12-04).
ROOT_FP="f6639a78bbbcbf9788aa4ca17a68d8b882ce048d92fbf4ae9711494befb4c5e2"
CA_HOST="$(echo "$CA_URL" | sed -E 's#https://([^/:]+).*#\1#')"

ssh "$SSH_HOST" "DOMAINS='$DOMAINS' RELOAD_UNITS='$RELOAD_UNITS' CA_URL='$CA_URL' ROOT_FP='$ROOT_FP' CA_HOST='$CA_HOST' bash -s" <<'REMOTE'
set -euo pipefail

# 1. Trust the station root CA system-wide. The root comes from the CA itself,
#    so its fingerprint is checked before it is trusted.
ROOT=/usr/local/share/ca-certificates/kgbvax-root-ca.crt
tmp=$(mktemp)
curl -fsSk "https://${CA_HOST}/roots.pem" -o "$tmp"
fp=$(openssl x509 -in "$tmp" -noout -fingerprint -sha256 | cut -d= -f2 | tr -d : | tr A-F a-f)
if [ "$fp" != "$ROOT_FP" ]; then
  echo "root CA fingerprint mismatch: got $fp" >&2; rm -f "$tmp"; exit 1
fi
sudo install -m 0644 "$tmp" "$ROOT"; rm -f "$tmp"
sudo update-ca-certificates >/dev/null

# 2. lego from the distribution.
command -v lego >/dev/null || sudo apt-get install -y -qq lego >/dev/null

# 3. Output directory and group.
getent group stationa-tls >/dev/null || sudo groupadd --system stationa-tls
sudo install -d -m 0750 -o root -g stationa-tls /etc/ssl/stationa
sudo install -d -m 0700 -o root -g root /var/lib/lego

# 4. Install hook: copy lego's files into /etc/ssl/stationa, then restart units.
sudo tee /usr/local/sbin/stationa-cert-install >/dev/null <<EOF
#!/bin/sh
# Called by lego after run/renew (LEGO_CERT_PATH, LEGO_CERT_KEY_PATH).
set -eu
install -m 0644 -o root -g stationa-tls "\$LEGO_CERT_PATH" /etc/ssl/stationa/fullchain.pem.new
install -m 0640 -o root -g stationa-tls "\$LEGO_CERT_KEY_PATH" /etc/ssl/stationa/key.pem.new
mv /etc/ssl/stationa/key.pem.new /etc/ssl/stationa/key.pem
mv /etc/ssl/stationa/fullchain.pem.new /etc/ssl/stationa/fullchain.pem
for u in ${RELOAD_UNITS}; do systemctl try-restart "\$u" || true; done
EOF
sudo chmod 0755 /usr/local/sbin/stationa-cert-install

# 5. Shared lego arguments.
args="--accept-tos --email pki@kgbvax.net --server ${CA_URL} --path /var/lib/lego --key-type ec256 --tls --tls.port :443"
for d in $DOMAINS; do args="$args -d $d"; done
sudo tee /etc/default/stationa-lego >/dev/null <<EOF
LEGO_ARGS="$args"
LEGO_CA_CERTIFICATES=$ROOT
EOF

# 6. Renewal: daily, renew when fewer than 10 of the 30 days are left.
sudo tee /etc/systemd/system/stationa-lego-renew.service >/dev/null <<'EOF'
[Unit]
Description=Renew the station TLS certificate from the bunt CA (lego, TLS-ALPN-01)
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
EnvironmentFile=/etc/default/stationa-lego
ExecStart=/bin/sh -c 'exec /usr/bin/lego $LEGO_ARGS renew --days 10 --renew-hook /usr/local/sbin/stationa-cert-install'
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=/var/lib/lego /etc/ssl/stationa
PrivateTmp=yes
PrivateDevices=yes
EOF
sudo tee /etc/systemd/system/stationa-lego-renew.timer >/dev/null <<'EOF'
[Unit]
Description=Daily check of the station TLS certificate

[Timer]
OnCalendar=*-*-* 04:17
RandomizedDelaySec=1h
Persistent=true

[Install]
WantedBy=timers.target
EOF
sudo systemctl daemon-reload

# 7. First certificate, if lego has none yet.
first=$(echo $DOMAINS | cut -d" " -f1)
if ! sudo test -f "/var/lib/lego/certificates/${first}.crt"; then
  sudo env LEGO_CA_CERTIFICATES=$ROOT sh -c "/usr/bin/lego $args run --run-hook /usr/local/sbin/stationa-cert-install"
fi
sudo systemctl enable --now stationa-lego-renew.timer
sudo openssl x509 -in /etc/ssl/stationa/fullchain.pem -noout -subject -ext subjectAltName -enddate
REMOTE

#!/usr/bin/env bash
#
# Offline test for deploy.sh: runs it against fake ssh/scp (no network) and
# checks that no MQTT password reaches the ssh command line or the remote
# script, and that the passwd seed holds the accounts. If mosquitto_passwd is
# installed locally, it also checks that `mosquitto_passwd -U` hashes the seed.
#
# Usage: ./deploy_test.sh   (exit 0 = pass)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$WORK/bin" "$WORK/remote"

# Fake scp: copy the local file to $WORK/remote/<basename of the remote path>.
cat > "$WORK/bin/scp" <<EOF
#!/usr/bin/env bash
cp "\$1" "$WORK/remote/\$(basename "\${2#*:}")"
EOF
# Fake ssh: record argv and the remote script read on stdin.
cat > "$WORK/bin/ssh" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$@" > "$WORK/ssh.argv"
cat > "$WORK/ssh.stdin"
EOF
chmod +x "$WORK/bin/scp" "$WORK/bin/ssh"

HF_PW="hf'pw;\$(touch $WORK/pwned)"
BR_PW="bridge:secret"
PATH="$WORK/bin:$PATH" SSH_HOST=test@example \
  HF_MQTT_PASSWORD="$HF_PW" BRIDGE_MQTT_PASSWORD="$BR_PW" \
  CONSOLE_MQTT_PASSWORD="" DIAL_MQTT_PASSWORD="" \
  bash "$SCRIPT_DIR/deploy.sh" > "$WORK/out.log"

fail() { echo "FAIL: $*" >&2; exit 1; }

for pw in "$HF_PW" "$BR_PW"; do
  grep -qF -- "$pw" "$WORK/ssh.argv" && fail "a password is on the ssh command line"
  grep -qF -- "$pw" "$WORK/ssh.stdin" && fail "a password is in the remote script"
done
grep -q 'mosquitto_passwd -b' "$WORK/ssh.stdin" && fail "remote still runs mosquitto_passwd -b"
[ -e "$WORK/pwned" ] && fail "a password was run as shell"

seed="$WORK/remote/mosquitto.passwd.seed"
[ -f "$seed" ] || fail "passwd seed was not copied"
expected="$(printf 'hf:%s\nbridge:%s' "$HF_PW" "$BR_PW")"
[ "$(cat "$seed")" = "$expected" ] || fail "passwd seed content is wrong"

if command -v mosquitto_passwd >/dev/null 2>&1; then
  mosquitto_passwd -U "$seed"
  grep -qF -- "$HF_PW" "$seed" && fail "mosquitto_passwd -U left a plaintext password"
  [ "$(cut -d: -f1 "$seed" | tr '\n' ' ')" = "hf bridge " ] || fail "hashed seed lost an account"
fi

# A line break in a password must stop the deploy before anything is copied.
rm -f "$WORK/remote/"* "$WORK/ssh.argv"
if PATH="$WORK/bin:$PATH" SSH_HOST=test@example HF_MQTT_PASSWORD=$'a\nb' \
  bash "$SCRIPT_DIR/deploy.sh" > /dev/null 2>&1; then
  fail "a password with a line break was accepted"
fi
[ -e "$WORK/ssh.argv" ] && fail "ssh ran despite a bad password"

echo "PASS"

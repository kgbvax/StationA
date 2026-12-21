# shellcheck shell=bash
#
# remote.sh — the remote half of shared/deploy/lib.sh.
#
# deploy_remote sends this file to the target ahead of a deploy.sh remote
# block. It only defines functions. Each function runs the same commands the
# deploy scripts ran before they shared them, so the remote command sequence
# stays the same (shared/deploy/dryrun.sh checks this).

# r_ensure_user USER creates a system user and group (no login, no home) if
# the user is missing.
r_ensure_user() {
  if ! id -u "$1" >/dev/null 2>&1; then
    sudo useradd --system --no-create-home --shell /usr/sbin/nologin "$1"
  fi
}

# r_ensure_group_member GROUP USER creates GROUP as a system group if it is
# missing and adds USER to it (for example the serial group dialout).
r_ensure_group_member() {
  getent group "$1" >/dev/null 2>&1 || sudo groupadd --system "$1"
  sudo usermod -aG "$1" "$2"
}

# r_prepare_dirs INSTALL_DIR CONFIG_DIR USER creates the install directory and
# the config directory (0755, owned by USER). systemd also creates the config
# directory through ConfigurationDirectory, but seed-once runs before the unit
# starts.
r_prepare_dirs() {
  sudo mkdir -p "$1"
  sudo install -d -o "$3" -g "$3" -m 0755 "$2"
}

# r_seed_once SRC DEST USER LABEL installs SRC as DEST (0600, owned by USER)
# only if DEST does not exist yet: the device owns its settings after the first
# deploy. It sets R_SEEDED to 1 when it installed the file, else to 0, so the
# caller can run first-seed-only steps.
# shellcheck disable=SC2034  # R_SEEDED is read by the calling remote block
r_seed_once() {
  if [ -e "$2" ]; then
    echo "   $4 exists at $2 -- leaving it untouched (seed-once)."
    R_SEEDED=0
  else
    sudo install -o "$3" -g "$3" -m 0600 "$1" "$2"
    echo "   seeded $4 at $2 (0600, owner $3)."
    R_SEEDED=1
  fi
}

# r_inject_toml_password CONFIG_FILE ENV_FILE... fills an empty `password = ""`
# line in the freshly seeded CONFIG_FILE with the hf MQTT password taken from
# the first readable ENV_FILE that has a *MQTT_PASSWORD= line. The password
# never leaves the device. It writes the installed config (in /etc), not the
# /tmp seed, because fs.protected_regular blocks root from opening another
# user's file in the sticky /tmp for writing.
r_inject_toml_password() {
  local cfg="$1"
  shift
  sudo grep -qE '^[[:space:]]*password[[:space:]]*=[[:space:]]*""' "$cfg" || return 0
  # One root python reads the env files itself and writes the config: the
  # password never appears in a sudo argv or env assignment, so it is not in
  # sudo's journal line (ENV=...) or in the process list.
  local rc=0
  sudo python3 - "$cfg" "$@" <<'PY' || rc=$?
import re, sys, pathlib
cfg = pathlib.Path(sys.argv[1])
pw = ""
for f in sys.argv[2:]:
    try:
        lines = pathlib.Path(f).read_text().splitlines()
    except OSError:
        continue  # missing or unreadable env file: try the next one
    for line in lines:
        m = re.match(r'^[A-Z0-9_]*MQTT_PASSWORD=(.*)$', line)
        if m:
            v = m.group(1)
            vm = re.match(r'^"(.*)"$', v)
            if vm:
                v = vm.group(1)
            if v:
                pw = v
            break
    if pw:
        break
if not pw:
    sys.exit(3)
t = cfg.read_text()
esc = pw.replace("\\", "\\\\").replace("\"", "\\\"")
t2, n = re.subn(r"^[ \t]*password[ \t]*=.*$", lambda _m: f'password = "{esc}"', t, count=1, flags=re.MULTILINE)
assert n == 1, "password line not found in config"
cfg.write_text(t2)  # opens existing file in place — owner/mode (service user, 0600) preserved
PY
  case $rc in
    0) echo "   injected hf MQTT password (pulled on-device from an existing service env) into the config." ;;
    3) echo "   !! No hf service env found to copy the password from. Set it on the device: sudo -e $cfg" ;;
    *) echo "   !! Injecting the hf MQTT password failed (exit $rc). Set it on the device: sudo -e $cfg" ;;
  esac
}

# r_stop SERVICE stops the unit if it runs.
r_stop() {
  sudo systemctl stop "$1.service" 2>/dev/null || true
}

# r_install_binary BINARY INSTALL_DIR moves /tmp/BINARY.new into place (0755).
r_install_binary() {
  sudo mv "/tmp/$1.new" "$2/$1"
  sudo chmod 755 "$2/$1"
}

# r_install_unit SERVICE moves /tmp/SERVICE.service into /etc/systemd/system.
r_install_unit() {
  sudo mv "/tmp/$1.service" "/etc/systemd/system/$1.service"
}

# r_enable_restart SERVICE reloads systemd, enables and restarts the unit, and
# prints its status.
r_enable_restart() {
  sudo systemctl daemon-reload
  sudo systemctl enable "$1.service"
  sudo systemctl restart "$1.service"
  echo "--- service status ---"
  sudo systemctl --no-pager --full status "$1.service" || true
}

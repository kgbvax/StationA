#!/usr/bin/env bash
#
# dryrun.sh — run a component's deploy.sh without touching any host, and
# capture everything it would ship and do.
#
# Usage:
#   shared/deploy/dryrun.sh <component-dir> <capture-dir> [deploy.sh args...]
#
# The script puts fake `ssh`, `scp`, `rsync` and `go` commands first in PATH:
#   - `go build -o X` writes a placeholder file X (nothing is compiled; the
#     placeholder is removed again after the run);
#     every go call is logged to <capture>/local.log.
#   - `scp SRC... HOST:DEST` copies each SRC into <capture>/files/<basename of DEST>
#     (or <basename of SRC> when DEST is a directory) and logs the call.
#   - `ssh HOST 'VAR=x ... bash -s' <<REMOTE` saves the remote script to
#     <capture>/remote-N.sh and its environment prefix to <capture>/remote-N.env,
#     then runs the remote script LOCALLY with fake privileged commands
#     (sudo, systemctl, useradd, install, mv, ...) that only log to
#     <capture>/remote.log. Non-privileged reads run for real against the local
#     machine, where /etc/<svc> does not exist, so the seed branches run.
#
# DRYRUN_EXISTS=1 runs the redeploy case: the files named by CONFIG_FILE and
# ENV_FILE in the remote environment already exist, so seed-once keeps them.
# The remote script runs against a private root under <capture>/root.
#
# Two captures of the same component (for example before and after a refactor)
# are equal in behavior when `shared/deploy/dryrun-compare.sh A B` reports no
# difference. Set any deploy.sh knob (MQTT_PASSWORD=x, ...)
# in the environment as usual. No host is contacted and no binary is built.
#
set -euo pipefail

if [[ $# -lt 2 ]]; then
  echo "usage: $0 <component-dir> <capture-dir> [deploy.sh args...]" >&2
  exit 2
fi
COMP="$(cd "$1" && pwd)"
CAP="$2"
shift 2
rm -rf "$CAP"
mkdir -p "$CAP/files" "$CAP/bin" "$CAP/rbin"
CAP="$(cd "$CAP" && pwd)"

# --- local fakes ---------------------------------------------------------------
cat > "$CAP/bin/go" <<'EOF'
#!/usr/bin/env bash
echo "go $*" >> "$DRYRUN_CAP/local.log"
out=""
prev=""
for a in "$@"; do
  [[ "$prev" == "-o" ]] && out="$a"
  prev="$a"
done
if [[ -n "$out" ]]; then
  mkdir -p "$(dirname "$out")"; echo "placeholder binary" > "$out"
  # Recorded so that dryrun.sh removes it after the run: a placeholder left in
  # dist/ breaks the next real `go build -o` with "not an object file".
  case "$out" in /*) echo "$out" ;; *) echo "$PWD/$out" ;; esac >> "$DRYRUN_CAP/.placeholders"
fi
exit 0
EOF

cat > "$CAP/bin/scp" <<'EOF'
#!/usr/bin/env bash
echo "scp $*" >> "$DRYRUN_CAP/local.log"
args=()
for a in "$@"; do
  case "$a" in -*) ;; *) args+=("$a") ;; esac
done
n=${#args[@]}
dest="${args[$((n-1))]}"
dpath="${dest#*:}"
i=0
while [[ $i -lt $((n-1)) ]]; do
  src="${args[$i]}"
  if [[ "$dpath" == */ || $((n-1)) -gt 1 ]]; then name="$(basename "$src")"; else name="$(basename "$dpath")"; fi
  if [[ -d "$src" ]]; then cp -R "$src" "$DRYRUN_CAP/files/$name"; else cp "$src" "$DRYRUN_CAP/files/$name"; fi
  i=$((i+1))
done
exit 0
EOF

cat > "$CAP/bin/rsync" <<'EOF'
#!/usr/bin/env bash
echo "rsync $*" >> "$DRYRUN_CAP/local.log"
exit 0
EOF

cat > "$CAP/bin/ssh" <<'EOF'
#!/usr/bin/env bash
# Skip ssh options; the first non-option word is the host, the rest the command.
while [[ $# -gt 0 ]]; do
  case "$1" in
    -o|-p|-i|-J|-l|-F) shift 2 ;;
    -*) shift ;;
    *) break ;;
  esac
done
host="$1"; shift
cmd="$*"
n=$(( $(cat "$DRYRUN_CAP/.ssh-count" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$DRYRUN_CAP/.ssh-count"
echo "ssh[$n] $host :: $cmd" >> "$DRYRUN_CAP/local.log"
if [[ "$cmd" == *"bash -s"* ]]; then
  cat > "$DRYRUN_CAP/remote-$n.sh"
  # The environment prefix: everything before "bash -s".
  prefix="${cmd%%bash -s*}"
  printf '%s\n' "$prefix" > "$DRYRUN_CAP/remote-$n.env"
  # Run against a private root: /etc, /opt and /var paths move under
  # $DRYRUN_CAP/root, so reads of the real local machine cannot change a branch.
  root="$DRYRUN_CAP/root"
  sed -E "s#(^|[^A-Za-z0-9_.])/(etc|opt|var)/#\1$root/\2/#g" "$DRYRUN_CAP/remote-$n.sh" > "$DRYRUN_CAP/.run-$n.sh"
  prefix="$(printf '%s' "$prefix" | sed -E "s#'/(etc|opt|var)/#'$root/\1/#g")"
  if [[ "${DRYRUN_EXISTS:-0}" == 1 ]]; then
    # Redeploy mode: the seeded files already exist on the "device".
    for f in $(printf '%s' "$prefix" | grep -oE "(CONFIG_FILE|ENV_FILE)='[^']+'" | sed -E "s/^[A-Z_]+='//; s/'$//"); do
      mkdir -p "$(dirname "$f")"; echo "# existing" > "$f"
    done
  fi
  echo "=== remote-$n" >> "$DRYRUN_CAP/remote.log"
  # Run the script from its file, not from stdin: a fake that drains stdin
  # (for "sudo tee f <<X") would otherwise eat the rest of a "bash -s" script.
  ( cd /tmp && PATH="$DRYRUN_CAP/rbin:$PATH" eval "$prefix bash \"\$DRYRUN_CAP/.run-$n.sh\"" < /dev/null ) \
    >> "$DRYRUN_CAP/remote.out" 2>&1 || echo "remote-$n exit $?" >> "$DRYRUN_CAP/remote.log"
else
  # A one-shot remote command: log it, read nothing.
  echo "=== remote-$n (command) $cmd" >> "$DRYRUN_CAP/remote.log"
fi
exit 0
EOF

# --- remote fakes: privileged and service-changing commands only log ------------
for c in sudo systemctl useradd usermod groupadd udevadm install mv chmod chown mkdir cp rm tee ln \
         journalctl setcap loginctl apt-get apt dpkg visudo reboot shutdown kill pkill; do
  cat > "$CAP/rbin/$c" <<EOF
#!/usr/bin/env bash
if [[ "$c" == "sudo" ]]; then
  # Reads that decide a branch run for real against the local machine.
  case "\${1:-}" in
    test|\\[) shift; test "\$@"; exit \$? ;;
  esac
  echo "sudo \$*" >> "\$DRYRUN_CAP/remote.log"
  # Feed stdin to nowhere so "sudo tee f <<X" does not block.
  [[ -t 0 ]] || cat > /dev/null
  exit 0
fi
echo "$c \$*" >> "\$DRYRUN_CAP/remote.log"
[[ -t 0 ]] || cat > /dev/null
exit 0
EOF
done
# id: the service user never exists locally, so the create branch runs.
# shellcheck disable=SC2016  # the fake expands $* when it runs
printf '#!/usr/bin/env bash\necho "id $*" >> "$DRYRUN_CAP/remote.log"\nexit 1\n' > "$CAP/rbin/id"
chmod +x "$CAP/bin/"* "$CAP/rbin/"*

export DRYRUN_CAP="$CAP"
set +e
( cd "$COMP" && PATH="$CAP/bin:$PATH" bash ./deploy.sh "$@" ) > "$CAP/deploy.out" 2>&1
rc=$?
set -e
echo "deploy.sh exit $rc" >> "$CAP/local.log"
rm -f "$CAP/.ssh-count"
# Remove the placeholder binaries that the fake go wrote into the component.
if [[ -f "$CAP/.placeholders" ]]; then
  while IFS= read -r ph; do
    [[ "$(cat "$ph" 2>/dev/null)" == "placeholder binary" ]] && rm -f "$ph"
  done < "$CAP/.placeholders"
  rm -f "$CAP/.placeholders"
fi
# Temp file names differ per run: normalize mktemp paths in the logs.
for f in "$CAP/local.log" "$CAP/remote.log" "$CAP/remote.out"; do
  [[ -f "$f" ]] && sed -E -i '' "s#/(private/)?var/folders/[^ ]+/tmp\.[A-Za-z0-9]+#<TMP>#g; s#/tmp/tmp\.[A-Za-z0-9]+#<TMP>#g; s#$CAP/root##g; s#[0-9]{8}-[0-9]{6}#<TS>#g" "$f"
done
rm -f "$CAP"/.run-*.sh
echo "captured in $CAP (deploy.sh exit $rc)"

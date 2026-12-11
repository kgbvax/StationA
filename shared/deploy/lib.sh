# shellcheck shell=bash
#
# lib.sh — the shared mechanics of the station deploy.sh scripts.
#
# A component's deploy.sh sources this file after it sets its variables and
# changes to its own directory:
#
#   SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
#   cd "$SCRIPT_DIR"
#   source ../shared/deploy/lib.sh
#
# The deploy.sh keeps everything that is specific to its service: the knobs,
# the seed config and EnvironmentFile contents, the systemd unit with its
# hardening, and any extra step. This file holds only the steps that are the
# same in every script. The remote half (remote.sh) is sent ahead of the
# script's own remote block by deploy_remote, so the remote block can call the
# r_* functions.
#
# The scripts run on the operator's Mac, so this file must work with bash 3.2
# (no associative arrays, no ${var,,}, no mapfile).
#
# Check a change with shared/deploy/dryrun.sh and dryrun-compare.sh: the
# shipped files, the ssh environment and the remote command sequence of every
# script must stay the same unless the change means to alter them.

DEPLOY_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# deploy_ssh_target sets SSH_TARGET from SSH_HOST and SSH_USER. A SSH_HOST that
# already has "user@" is used as it is.
deploy_ssh_target() {
  if [[ "$SSH_HOST" == *"@"* ]]; then
    SSH_TARGET="$SSH_HOST"
  else
    SSH_TARGET="${SSH_USER}@${SSH_HOST}"
  fi
}

# toml_escape escapes backslash and double quote for a TOML basic string or a
# systemd double-quoted EnvironmentFile value (the same escaping rules).
toml_escape() {
  local s="$1"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  printf '%s' "$s"
}

# deploy_tmpfile NAME creates a temp file readable only by the user (umask
# 077), stores its path in the variable NAME, and removes it when the script
# exits. Use it for seeds (they can hold a secret) and for the unit file.
DEPLOY_TMPFILES=""
deploy_tmpfile() {
  local f
  f="$(umask 077; mktemp)"
  eval "$1=\"\$f\""
  # Quote each path: a TMPDIR with a space must not leave a secret seed behind.
  DEPLOY_TMPFILES="$DEPLOY_TMPFILES $(printf '%q' "$f")"
  # shellcheck disable=SC2064  # expand the list now, when the trap is set
  trap "rm -f $DEPLOY_TMPFILES" EXIT
}

# deploy_build_go PKG [LDFLAGS [LABEL]] cross-compiles PKG for the Pi
# (linux/arm64, static) to dist/<BINARY>-linux-arm64 and sets DEPLOY_OUT to
# that path. LDFLAGS replaces the default "-s -w" (for example to add a -X
# version stamp). LABEL replaces BINARY in the progress line. The flags are an
# argument, not an environment variable, so a GO_LDFLAGS left in the
# operator's shell cannot change the build.
deploy_build_go() {
  local pkg="$1" ldflags="${2:--s -w}" label="${3:-$BINARY}"
  echo ">> Building ${label} for linux/arm64..."
  DEPLOY_OUT="dist/${BINARY}-linux-arm64"
  mkdir -p dist
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="$ldflags" -o "$DEPLOY_OUT" "$pkg"
  echo "   built $DEPLOY_OUT"
}

# deploy_scp SRC NAME copies SRC to /tmp/NAME on the target.
deploy_scp() {
  scp "$1" "${SSH_TARGET}:/tmp/$2"
}

# deploy_remote VAR... runs the remote block read from stdin on the target,
# with the named variables set in its environment (VAR='value'). remote.sh is
# sent first, so the block can call the r_* functions. A value must not
# contain a single quote: the environment rides on the ssh command line in
# single quotes. Secrets must never be passed this way; they travel in the
# 0600 seed files.
deploy_remote() {
  local prefix="" v val
  for v in "$@"; do
    val="${!v}"
    if [[ "$val" == *"'"* ]]; then
      echo "!! deploy_remote: $v contains a single quote, which cannot be passed safely." >&2
      return 1
    fi
    prefix="${prefix}${v}='${val}' "
  done
  # shellcheck disable=SC2029  # the prefix is meant to expand locally
  { cat "$DEPLOY_LIB_DIR/remote.sh"; cat; } | ssh "$SSH_TARGET" "${prefix}bash -s"
}

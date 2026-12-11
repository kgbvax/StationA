#!/usr/bin/env bash
#
# dryrun-compare.sh — compare two dryrun.sh captures.
#
# Usage: shared/deploy/dryrun-compare.sh <capture-a> <capture-b>
#
# Compares what matters for behavior: the shipped files (unit, seeds, binary
# placeholder), the remote environment prefixes, the logged local commands
# (go, scp, ssh) and the logged remote commands. The operator-facing echo
# output (deploy.out, remote.out) is shown as a separate, informational diff.
# Exit status 0 = equal in behavior, 1 = different.
set -uo pipefail
a="$1"; b="$2"; rc=0
diff -r "$a/files" "$b/files" || rc=1
for f in local.log remote.log; do
  diff -u "$a/$f" "$b/$f" || rc=1
done
for e in "$a"/remote-*.env; do
  diff -u "$e" "$b/$(basename "$e")" || rc=1
done
if ! diff -q "$a/remote.out" "$b/remote.out" >/dev/null 2>&1 || ! diff -q "$a/deploy.out" "$b/deploy.out" >/dev/null 2>&1; then
  echo "--- (informational) operator output differs:"
  diff -u "$a/deploy.out" "$b/deploy.out"
  diff -u "$a/remote.out" "$b/remote.out"
fi
[[ $rc -eq 0 ]] && echo "EQUAL in behavior"
exit $rc

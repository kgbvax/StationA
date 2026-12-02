#!/bin/sh
# Starts "antcompare test" as a transient systemd user unit, so the test keeps
# running after the ssh session ends. Arguments go to "antcompare test".
#   ~/antcompare/start-test.sh -tag night-1
#   tail -f ~/antcompare/logs/<file>          follow the output
#   systemctl --user stop antcompare-test     stop the test (the cleanup runs)
set -eu
dir="$HOME/antcompare"
mkdir -p "$dir/logs"
if systemctl --user is-active --quiet antcompare-test; then
	echo "a test runs already: systemctl --user status antcompare-test" >&2
	exit 1
fi
log="$dir/logs/test-$(date -u +%Y%m%d-%H%M).log"
systemd-run --user --quiet --collect --unit=antcompare-test \
	--working-directory="$dir" --property=TimeoutStopSec=120 \
	sh -c 'log=$1; shift; exec ./antcompare test "$@" >>"$log" 2>&1' sh "$log" "$@"
echo "started. log: $log"
echo "follow: tail -f $log"
echo "stop:   systemctl --user stop antcompare-test"

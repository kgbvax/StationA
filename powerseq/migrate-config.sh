#!/usr/bin/env bash
#
# Idempotent in-place migrations of an existing powerseq config.toml. deploy.sh
# runs this on the target after the seed-once step, so a config the device
# already owns picks up new required settings without a hand edit. Every
# migration checks for its own marker first; an up-to-date config is left
# byte-for-byte untouched.
#
# Applied migrations are sticky: a migration that ran, or whose section was
# already there, adds one `# migrated: N` comment line at the top of the
# file, and a migration whose line is present never runs again. So an
# operator can remove a migrated section (for example the idle shutdown:
# shutdown_minutes and [[idle_shutdown]]) and the next deploy does not add it
# back. A config from
# before these lines gets them on its first deploy with this script (a
# comment-only change, backed up and validated like any migration).
#
# Usage: migrate-config.sh <config.toml>
#   exit 0 = nothing to do or migrated (prints "migrated: ..." per change)
#   exit 1 = error (file unchanged)
#
# Env: SHUTDOWN_MINUTES (default 120) — [idle] shutdown_minutes to add.
#
# Migrations:
#   1. idle shutdown (2026-10-19): a config with [[standby]] + [[shutdown]] but
#      no [[idle_shutdown]] gets `shutdown_minutes` in [idle] and an
#      [[idle_shutdown]] list = its own [[shutdown]] steps + a bwpc sleep
#      (power/shack-pc sleep, not retained). Copying the live [[shutdown]]
#      keeps any site edits to it. The shack PC steps of [[shutdown]] (a wol
#      step and every step that names power/shack-pc or power/shack-pc-mains,
#      i.e. the migration 3 teardown) are not copied: the idle shutdown never
#      shuts bwpc down or cuts its mains, it only puts bwpc to sleep.
#   2. auto_start chain (2026-11-27): a config with no [[auto_start]] and no
#      auto_op_slot gets auto_op_slot, auto_op_beat_s and pa_slot in [mqtt]
#      and the example [[auto_start]] list (bwpc wake, the four programs on
#      bwpc, 75auto online). The bwpc wol step copies mac, broadcast and poke
#      from the live [[startup]] wol step (pc-boot), so the real MAC stays.
#   3. PC shutdown on stop (2026-12-02): a config with [[shutdown]] and no
#      shutdown action gets five [[shutdown]] steps at the end of the file
#      (TOML keeps the array order of the document): pc-wake (wol, mac,
#      broadcast and poke copied from pc-boot), wait-pc-online, pc-shutdown
#      (not retained), wait-pc-off (offline held 150 s) and pc-mains-off.
#      Needs winpc-power-bridge with the shutdown action on bwpc.
#   4. PC first on start (2026-12-02): a config whose [[startup]] has psu-on,
#      psu-settle and pc-boot, and no pc-mains-settle, gets the PC boot in
#      front of the PSU: the psu-on block becomes pc-mains-settle (delay 10 s)
#      + pc-boot, the psu-settle block becomes psu-on, the old pc-boot block
#      goes. Result: pc-mains-on, pc-mains-settle, pc-boot, psu-on, ... The
#      blocks keep their own keys (the real MAC stays); comment lines inside
#      the moved blocks are dropped.
#   5. PC teardown guards (2026-12-21): a config whose [[shutdown]] has the
#      wait-pc-off step and no skip_if_state gets
#      `skip_if_state = { slot = "power/shack-pc-mains", field = "power",
#      value = "off" }` on pc-wake, wait-pc-online, pc-shutdown and
#      wait-pc-off (a stop on a station that is already off ends at once
#      instead of a wait-pc-online fault), and a wait-pc-power-off step after
#      wait-pc-off (apower below 10 W held 20 s, absent_ok, 600 s) before the
#      PC mains cut. Needs shelly-power-bridge with apower in /state for the
#      check; without it the step passes with a warning (the old guard).
set -euo pipefail

CFG="${1:?usage: migrate-config.sh <config.toml>}"
SHUTDOWN_MINUTES="${SHUTDOWN_MINUTES:-120}"
[ -f "$CFG" ] || { echo "migrate-config: $CFG not found" >&2; exit 1; }

has() { grep -Eq "$1" "$CFG"; }
# marked N: migration N already ran on this file (sticky, see the header).
marked() { grep -Eq "^# migrated: $1( |$)" "$CFG"; }
APPLIED=""   # migrations to mark at the end (ran now, or section already there)

# --- 1. idle shutdown -------------------------------------------------------
if marked 1; then
  : # applied before (the section may have been removed on purpose)
elif has '^[[:space:]]*\[\[idle_shutdown\]\]' || has '^[[:space:]]*shutdown_minutes[[:space:]]*='; then
  APPLIED="$APPLIED 1" # already migrated (or hand-configured)
elif ! has '^[[:space:]]*\[\[standby\]\]' || ! has '^[[:space:]]*\[\[shutdown\]\]' || ! has '^[[:space:]]*\[idle\]'; then
  echo "migrate-config: no [[standby]]/[[shutdown]]/[idle] — idle shutdown not added"
else
  TMP="$(mktemp)"
  trap 'rm -f "$TMP"' EXIT
  awk -v mins="$SHUTDOWN_MINUTES" '
    # A [[shutdown]] block is copied unless it is a shack PC step (wol, or
    # it names power/shack-pc*): the idle shutdown only sleeps bwpc.
    function flush_block() {
      if (nblk > 0 && !skip) blocks = blocks "\n[[idle_shutdown]]\n" blk
      nblk = 0; blk = ""; skip = 0
    }
    {
      line = $0
      trimmed = line; sub(/^[ \t]+/, "", trimmed)
      is_header = (substr(trimmed, 1, 1) == "[")

      # [idle]: add shutdown_minutes right after the header (keys of a table
      # must precede the next header; order within the table is free).
      if (trimmed ~ /^\[idle\][ \t]*(#.*)?$/) {
        print line
        print "# Full power-down after this long without activity (> timeout_minutes)."
        print "# Added by migrate-config.sh; 0 disables (remove [[idle_shutdown]] too)."
        print "shutdown_minutes = " mins
        if (in_shut) flush_block()   # [idle] after the last [[shutdown]] block
        in_shut = 0
        next
      }

      # Collect the key lines of every [[shutdown]] block (comments and blank
      # lines dropped; a block ends at the next table header).
      if (is_header) {
        if (in_shut) flush_block()
        in_shut = (trimmed ~ /^\[\[shutdown\]\][ \t]*(#.*)?$/)
        print line
        next
      }
      if (in_shut && trimmed != "" && substr(trimmed, 1, 1) != "#") {
        blk = blk line "\n"; nblk++
        if (trimmed ~ /^kind[ \t]*=[ \t]*"wol"/ || trimmed ~ /"power\/shack-pc/) skip = 1
      }
      print line
    }
    END {
      if (in_shut) flush_block()
      print ""
      print "# --- idle shutdown (added by migrate-config.sh) ------------------------------"
      print "# The [[shutdown]] steps plus a shack PC sleep, run from standby once"
      print "# [idle] shutdown_minutes have passed since the last activity."
      printf "%s", blocks
      print ""
      print "[[idle_shutdown]]"
      print "name = \"pc-sleep\""
      print "kind = \"cmd\""
      print "slot = \"power/shack-pc\""
      print "action = \"sleep\""
      print "value = \"now\""
      print "retain = false"
    }
  ' "$CFG" > "$TMP"
  cat "$TMP" > "$CFG"   # in place: keeps owner + mode of the 0600 file
  echo "migrated: idle shutdown (shutdown_minutes = ${SHUTDOWN_MINUTES}, [[idle_shutdown]] = [[shutdown]] without the PC steps + pc-sleep)"
  APPLIED="$APPLIED 1"
fi

# --- 2. auto_start chain ----------------------------------------------------
if marked 2; then
  : # applied before (the section may have been removed on purpose)
elif has '^[[:space:]]*\[\[auto_start\]\]' || has '^[[:space:]]*auto_op_slot[[:space:]]*='; then
  APPLIED="$APPLIED 2" # already migrated (or hand-configured)
elif ! has '^[[:space:]]*\[mqtt\]'; then
  echo "migrate-config: no [mqtt] — auto_start chain not added"
else
  TMP2="$(mktemp)"
  trap 'rm -f "${TMP:-}" "$TMP2"' EXIT
  awk '
    {
      line = $0
      trimmed = line; sub(/^[ \t]+/, "", trimmed)
      if (trimmed ~ /^\[mqtt\][ \t]*(#.*)?$/) {
        print line
        print "# 75auto session hold, auto_start refusal and PA standby on the session"
        print "# start. Added by migrate-config.sh; \"\" disables."
        print "auto_op_slot = \"auto-op\""
        print "auto_op_beat_s = 30"
        print "pa_slot = \"pa\""
        next
      }
      # The first wol step of [[startup]] (pc-boot): keep its mac/broadcast/poke.
      if (substr(trimmed, 1, 1) == "[") {
        if (in_start && is_wol) done_wol = 1
        in_start = (trimmed ~ /^\[\[startup\]\][ \t]*(#.*)?$/) && !done_wol
        is_wol = 0; m = ""; b = ""; p = ""
      } else if (in_start) {
        if (trimmed ~ /^kind[ \t]*=[ \t]*"wol"/) is_wol = 1
        if (trimmed ~ /^mac[ \t]*=/) m = line
        if (trimmed ~ /^broadcast[ \t]*=/) b = line
        if (trimmed ~ /^poke[ \t]*=/) p = line
        if (is_wol) { wm = m; wb = b; wp = p }
      }
      print line
    }
    function step(name, kind) {
      print ""
      print "[[auto_start]]"
      print "name = \"" name "\""
      print "kind = \"" kind "\""
    }
    END {
      if (wm == "") wm = "mac = \"00:00:00:00:00:00\"    # REPLACE with the bwpc NIC MAC"
      print ""
      print "# --- auto_start chain (added by migrate-config.sh) ---------------------------"
      print "# The 75AUTO Start of hf_console: startup or wake first, then these steps."
      print "# The step name is the progress row of the page. See config.example.toml."
      step("bwpc", "wol")
      print wm
      if (wb != "") print wb
      if (wp != "") print wp
      step("bwpc", "wait_status")
      print "slots = [\"power/shack-pc\"]"
      print "timeout_s = 300"
      n = split("aethersdr wsjtx 75auto", progs, " ")
      for (i = 1; i <= n; i++) {
        step(progs[i], "cmd")
        print "slot = \"power/shack-pc\""
        print "action = \"ensure_program\""
        print "value = \"" progs[i] "\""
        print "retain = false"
        step(progs[i], "wait_state")
        print "slot = \"power/shack-pc\""
        print "field = \"program_" progs[i] "\""
        print "value = \"ready\""
        print "fresh = true"
        print "fail_value = \"failed\""
      }
      step("75auto", "wait_status")
      print "slots = [\"hf/auto-op\"]"
    }
  ' "$CFG" > "$TMP2"
  cat "$TMP2" > "$CFG"   # in place: keeps owner + mode of the 0600 file
  echo "migrated: auto_start chain ([mqtt] auto_op_slot/auto_op_beat_s/pa_slot + [[auto_start]])"
  APPLIED="$APPLIED 2"
fi

# --- 3. PC shutdown on stop ---------------------------------------------------
if marked 3; then
  : # applied before (the steps may have been removed on purpose)
elif has '^[[:space:]]*action[[:space:]]*=[[:space:]]*"shutdown"'; then
  APPLIED="$APPLIED 3" # already migrated (or hand-configured)
elif ! has '^[[:space:]]*\[\[shutdown\]\]'; then
  echo "migrate-config: no [[shutdown]] — PC shutdown not added"
else
  TMP3="$(mktemp)"
  trap 'rm -f "${TMP:-}" "${TMP2:-}" "$TMP3"' EXIT
  awk '
    {
      line = $0
      trimmed = line; sub(/^[ \t]+/, "", trimmed)
      # The first wol step of [[startup]] (pc-boot): keep its mac/broadcast/poke.
      if (substr(trimmed, 1, 1) == "[") {
        if (in_start && is_wol) done_wol = 1
        in_start = (trimmed ~ /^\[\[startup\]\][ \t]*(#.*)?$/) && !done_wol
        is_wol = 0; m = ""; b = ""; p = ""
      } else if (in_start) {
        if (trimmed ~ /^kind[ \t]*=[ \t]*"wol"/) is_wol = 1
        if (trimmed ~ /^mac[ \t]*=/) m = line
        if (trimmed ~ /^broadcast[ \t]*=/) b = line
        if (trimmed ~ /^poke[ \t]*=/) p = line
        if (is_wol) { wm = m; wb = b; wp = p }
      }
      print line
    }
    function step(name, kind) {
      print ""
      print "[[shutdown]]"
      print "name = \"" name "\""
      print "kind = \"" kind "\""
    }
    END {
      if (wm == "") wm = "mac = \"00:00:00:00:00:00\"    # REPLACE with the bwpc NIC MAC"
      print ""
      print "# --- PC shutdown on stop (added by migrate-config.sh) ------------------------"
      print "# The last [[shutdown]] steps: wake bwpc, shut Windows down, confirm that it"
      print "# stays offline 150 s, then cut the PC mains. See config.example.toml."
      step("pc-wake", "wol")
      print wm
      if (wb != "") print wb
      if (wp != "") print wp
      step("wait-pc-online", "wait_status")
      print "slots = [\"power/shack-pc\"]"
      print "timeout_s = 180"
      step("pc-shutdown", "cmd")
      print "slot = \"power/shack-pc\""
      print "action = \"shutdown\""
      print "value = \"now\""
      print "retain = false"
      step("wait-pc-off", "wait_status")
      print "slots = [\"power/shack-pc\"]"
      print "state = \"offline\""
      print "hold_ms = 150000"
      print "timeout_s = 300"
      step("pc-mains-off", "cmd")
      print "slot = \"power/shack-pc-mains\""
      print "action = \"set_power\""
      print "value = \"off\""
    }
  ' "$CFG" > "$TMP3"
  cat "$TMP3" > "$CFG"   # in place: keeps owner + mode of the 0600 file
  echo "migrated: PC shutdown on stop ([[shutdown]] + pc-wake, wait-pc-online, pc-shutdown, wait-pc-off, pc-mains-off)"
  APPLIED="$APPLIED 3"
fi

# --- 4. PC first on start -----------------------------------------------------
if marked 4; then
  : # applied before
elif has '^[[:space:]]*name[[:space:]]*=[[:space:]]*"pc-mains-settle"'; then
  APPLIED="$APPLIED 4" # already migrated (or hand-configured)
else
  TMP4="$(mktemp)"
  trap 'rm -f "${TMP:-}" "${TMP2:-}" "${TMP3:-}" "$TMP4"' EXIT
  # Split the file into chunks at every table header. A [[startup]] chunk is
  # named by its name key. Only psu-on, psu-settle and pc-boot are touched.
  if awk '
    function flush() { n++; chunk[n] = buf; nm[n] = cur; buf = ""; cur = "" }
    {
      line = $0
      trimmed = line; sub(/^[ \t]+/, "", trimmed)
      if (substr(trimmed, 1, 1) == "[") {
        if (NR > 1) flush()
        in_start = (trimmed ~ /^\[\[startup\]\][ \t]*(#.*)?$/)
      } else if (in_start && trimmed ~ /^name[ \t]*=/) {
        v = trimmed; sub(/^name[ \t]*=[ \t]*"/, "", v); sub(/".*$/, "", v); cur = v
      }
      buf = buf line "\n"
    }
    # Key lines only (comments dropped), one blank line after the block.
    function keys(s,   out, k, i, ln, t) {
      k = split(s, ln, "\n"); out = ""
      for (i = 1; i <= k; i++) {
        t = ln[i]; sub(/^[ \t]+/, "", t)
        if (t != "" && substr(t, 1, 1) != "#") out = out ln[i] "\n"
      }
      return out "\n"
    }
    END {
      flush()
      for (i = 1; i <= n; i++) { if (nm[i] == "psu-on") on = i; if (nm[i] == "psu-settle") st = i; if (nm[i] == "pc-boot") bt = i }
      if (!on || !st || !bt || !(on < st && st < bt)) exit 3
      for (i = 1; i <= n; i++) {
        if (i == on) {
          printf "# PC first (added by migrate-config.sh): NIC standby power, then boot.\n"
          printf "[[startup]]\nname = \"pc-mains-settle\"\nkind = \"delay\"\nduration_s = 10\n\n"
          printf "%s", keys(chunk[bt])
        } else if (i == st) {
          printf "%s", keys(chunk[on])
        } else if (i != bt) {
          printf "%s", chunk[i]
        }
      }
    }
  ' "$CFG" > "$TMP4"; then
    cat "$TMP4" > "$CFG"   # in place: keeps owner + mode of the 0600 file
    echo "migrated: PC first on start ([[startup]] pc-mains-on, pc-mains-settle, pc-boot, psu-on, ...)"
    APPLIED="$APPLIED 4"
  else
    echo "migrate-config: [[startup]] has no psu-on < psu-settle < pc-boot — PC-first order not applied"
  fi
fi

# --- 5. PC teardown guards ---------------------------------------------------
if marked 5; then
  : # applied before (the lines may have been removed on purpose)
elif has '^[[:space:]]*skip_if_state[[:space:]]*=' || has '^[[:space:]]*name[[:space:]]*=[[:space:]]*"wait-pc-power-off"'; then
  APPLIED="$APPLIED 5" # already migrated (or hand-configured)
elif ! has '^[[:space:]]*name[[:space:]]*=[[:space:]]*"wait-pc-off"'; then
  echo "migrate-config: no wait-pc-off step — PC teardown guards not added"
else
  TMP6="$(mktemp)"
  trap 'rm -f "${TMP:-}" "${TMP2:-}" "${TMP3:-}" "${TMP4:-}" "$TMP6"' EXIT
  # Chunks at every table header; in the four PC [[shutdown]] blocks the new
  # lines go right after the last key line (before the comments that lead
  # into the next block).
  awk '
    function flush(   k, ln, i, last, t) {
      if (in_shut && (cur == "pc-wake" || cur == "wait-pc-online" || cur == "pc-shutdown" || cur == "wait-pc-off")) {
        k = split(buf, ln, "\n"); last = 0
        for (i = 1; i < k; i++) {
          t = ln[i]; sub(/^[ \t]+/, "", t)
          if (t != "" && substr(t, 1, 1) != "#") last = i
        }
        for (i = 1; i < k; i++) {
          print ln[i]
          if (i != last) continue
          print "skip_if_state = { slot = \"power/shack-pc-mains\", field = \"power\", value = \"off\" }"
          if (cur != "wait-pc-off") continue
          print ""
          print "# Positive power-off check (added by migrate-config.sh): the plug reads"
          print "# the PC below 10 W for 20 s before the mains cut. absent_ok: without a"
          print "# live apower the step passes (the offline hold above is the guard)."
          print "[[shutdown]]"
          print "name = \"wait-pc-power-off\""
          print "kind = \"wait_state\""
          print "slot = \"power/shack-pc-mains\""
          print "field = \"apower\""
          print "below = 10.0"
          print "absent_ok = true"
          print "hold_ms = 20000"
          print "timeout_s = 600"
        }
      } else {
        printf "%s", buf
      }
      buf = ""; cur = ""
    }
    {
      line = $0
      trimmed = line; sub(/^[ \t]+/, "", trimmed)
      if (substr(trimmed, 1, 1) == "[") {
        flush()
        in_shut = (trimmed ~ /^\[\[shutdown\]\][ \t]*(#.*)?$/)
      } else if (in_shut && trimmed ~ /^name[ \t]*=/) {
        v = trimmed; sub(/^name[ \t]*=[ \t]*"/, "", v); sub(/".*$/, "", v); cur = v
      }
      buf = buf line "\n"
    }
    END { flush() }
  ' "$CFG" > "$TMP6"
  cat "$TMP6" > "$CFG"   # in place: keeps owner + mode of the 0600 file
  echo "migrated: PC teardown guards (skip_if_state on the PC steps, wait-pc-power-off before pc-mains-off)"
  APPLIED="$APPLIED 5"
fi

# --- sticky markers ---------------------------------------------------------
# At the top of the file, before the first table, so deleting a section at the
# end of the file does not take a marker with it.
if [ -n "$APPLIED" ]; then
  TMP5="$(mktemp)"
  trap 'rm -f "${TMP:-}" "${TMP2:-}" "${TMP3:-}" "${TMP4:-}" "${TMP6:-}" "$TMP5"' EXIT
  {
    for n in $APPLIED; do
      printf '# migrated: %s (migrate-config.sh; keep this line, it stops the migration from adding a removed section again)\n' "$n"
    done
    cat "$CFG"
  } > "$TMP5"
  cat "$TMP5" > "$CFG"   # in place: keeps owner + mode of the 0600 file
fi

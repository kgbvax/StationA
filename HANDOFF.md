# Handoff: 40 m antenna A/B test (Vertical against Fan dipole)

Date: 2026-12-02.

## Goal

Find out which 40 m antenna is better for FT8, on transmit (TX, who hears me) and on
receive (RX, who I hear). Antenna A is the Vertical on switch port 3. Antenna B is the Fan
dipole on switch port 6. The tool is `antcompare` (`antcompare/` in this repo). Its `test`
command drives 75auto on the shack PC bwpc. 75auto is the automatic FT8 operator in the
separate repo `~/dev/75auto`. During the test, antcompare changes the antenna and the
callsign together in 2-minute blocks:

- DL9ET on antenna A.
- DC2W on antenna B.
- DL9ET before and after the test. DL9ET is also the call for regular operation.

## What is done

| Change | Where | State |
|---|---|---|
| The report and the summary name the antennas instead of A/B. Each line says which antenna a positive value favors. Charts and single spots have the color of the stronger antenna. | stationa cfb32e4, merge 9018758 | pushed |
| RX comes from the WSJT-X decodes that 75auto records on bwpc, not from PSK Reporter. | stationa b5947a4, merge 3fb5ffc | pushed |
| Call B is DC2W (was DL9ET/P). | stationa 545c18a | pushed |
| DC2W added to `[remote] my_calls` in `C:\Users\iotte\75auto\75auto.toml` on bwpc. 75auto restarted at 15:46 local time and is online. | bwpc | live, backup `75auto.toml.bak-20261202-154625` |
| The old QSY rules (moves of the TX offset) are removed from the rule sets `everyday.gess` and `antcompare.gess`. Congestion is now measured only. | 75auto f864423, merge 96b251d (75auto main is at 51c105d) | merged, not pushed, not deployed |

Runs 20261202-1150-40m and 20261202-1052-40m were analyzed again with the decodes:

| Run | TX | RX |
|---|---|---|
| 1150 (1 h) | Fan dipole stronger by 5.2 dB | Fan dipole stronger by 2.0 dB (95% CI 1.4 .. 2.6), 251 stations, 837 pairs |
| 1052 (14 min) | Fan dipole stronger by 3.5 dB | Fan dipole stronger by 2.6 dB (95% CI 1.5 .. 3.7), 90 stations, 128 pairs |

The Fan dipole is better in both directions. Its advantage on RX is smaller than on TX.

## Current state

- stationa main is 545c18a and is pushed. There is no CI. Work lands by a merge to main.
- The current binary is `~/dev/stationa/.claude/worktrees/bmrec-station-hold/antcompare/antcompare`.
  That worktree has main checked out.
- The run store is `~/.local/share/antcompare`. A copy from before the new analysis is in
  `/tmp/ac-store-backup-*`. The recordings used for the analysis are in `/tmp/ac-rec/`.
  macOS can delete both `/tmp` copies.
- bwpc runs 75auto version 2ceffdd. That version still has the old QSY rules.
- The 75auto worktree `~/dev/75auto/.claude/worktrees/no-qsy-rules` still exists.

## Open problems

1. The old QSY rules are still live on bwpc, because 75auto main is not deployed. In earlier
   runs these moves made the TX frequency worse and disturbed the antenna test. Only the
   operator decides a 75auto deploy. A deploy stops the running 75auto session.
2. The rule `block-busy-offset` stays in both rule sets. It takes the own periods from
   the even/odd periods of the next batch, not from the Tx period of the CQ. After a pause
   in the CQ periods, stations that answer on the own frequency count as busy. The global
   `*busy-offset-check*` switches the rule off.
3. No call change to DC2W ran yet. 75auto does not publish its `my_calls` list, so nobody
   could read the new list back. If DC2W is missing, 75auto refuses the change with
   `not allowed`. The antcompare preflight does not check `my_calls`.
4. No live `antcompare test` has run with the automatic copy of the decodes. The copy over
   ssh/scp ran once by hand for run 1052 (about 9 s).
5. The 75auto log files on bwpc are empty (64 bytes). For the earlier QSYs, nobody can
   confirm which rule fired.
6. Runs before today use DL9ET/P as call B, and new runs use DC2W. A pooled report
   (`antcompare pool`) therefore mixes two calls for antenna B.

## Next steps

1. Decide whether to deploy 75auto main before the next test, to remove the QSY rules on
   bwpc. If yes, run it in `~/dev/75auto`, then push 75auto main:

   ```bash
   scripts/deploy.sh --operator-asked
   ```

2. Touch the 75AUTO page at the station, then start the test from the binary folder. The
   defaults are 40 m, DL9ET on port 3, DC2W on port 6, and 90 minutes:

   ```bash
   ./antcompare test -open
   ```

3. Watch the first DC2W block. Make sure that WSJT-X shows DC2W and that 75auto reports no
   `not allowed`.
4. In the summary, make sure that the RX source line says "WSJT-X decodes from the 75auto
   recording" and not PSK Reporter.
5. Optional: change `block-busy-offset` so that it uses the Tx period of the CQ.

## Key decisions and why

- RX comes from the 75auto decodes. PSK Reporter reports a heard station only about once
  in 20 minutes (in run 1150: minimum gap 1185 s, median about 23 min). An RX pair needs
  the same station on both antennas within one 2-minute block, so PSK Reporter gave 0
  pairs. The decodes gave 837 pairs in run 1150.
- A decode counts only for the FT8 period in which it was received. antcompare drops a
  decode when one of these is true:
  - the station transmitted in that period;
  - the antenna changed in that period;
  - the decode is outside the run, on another band, or not in a block;
  - the decode has low confidence;
  - it is a second decode of the same station in the same period.

  The aim is that each decode belongs to exactly one antenna.
- `test` copies the recording right after the session, before the PSK Reporter upload wait.
  bwpc can go to sleep after the session, and then the copy fails.
- If a `-refetch` fails, antcompare keeps the decodes that it stored before, because a
  sleeping bwpc must not destroy the RX data. Without any decodes, RX falls back to PSK
  Reporter, and the summary says so.
- Both test calls are standard calls (DL9ET and DC2W). A CQ of a standard call carries the
  grid, so PSK Reporter knows the sender locator. Nonstandard calls such as DL9ET/A carry
  no grid, and horstreporter then has no TX spots. DC2W also avoids the question whether
  `/P` is permitted at the home station.
- The QSY rules are removed and the congestion map only measures. The rules used the wrong
  periods as own periods, counted answers to the own CQ as busy, and the QSYs made the
  situation worse. The Go mechanism for a TX move stays in 75auto for later use.
- The verdict constants in `antcompare/internal/analysis/types.go` did not change, because
  `analysis.json` stores them. Only the displayed text names the antennas.
- The charts color a value by the stronger antenna, and a value that rounds to 0.0 dB is
  grey. The reader sees the direction without the sign convention (B minus A).

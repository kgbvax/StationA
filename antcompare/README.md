# antcompare

antcompare runs an FT8 antenna A/B test on the station and exports the result for the
[HB9HIT FT8 Antenna Comparator](https://hb9hit.com/ft8-compare/en/). It is a command-line
tool for the operator. It is not a slot and not a service.

There are two ways to run it. `test` is the automatic one: it drives 75auto, changes the
test callsign (DL9ET on antenna A, DL9ET/P on antenna B; DL9ET before and after) together with the antenna, waits for the
uploads and writes the report (see "Two-call test"). `run` and `export` are the manual way:
you keep one callsign and call CQ yourself. antcompare alternates the two antennas in blocks
of FT8 slots and records what the station did. Afterwards it gets the PSKReporter spots from
horstreporter and labels each spot with the antenna that was on the air in its slot. In the
two-call test, call A always goes with antenna A and call B with antenna B, so the sender
call of a TX spot alone gives its antenna; the time stamp only places the spot in a block.

## How it works

- `run` sends the one-shot antenna-select band choice
  `{"choose":{"band":"40m","port":…}}` on `muehle/hf/antenna-select/cmd`. A block of 20
  slots (5 min) on antenna A follows a block of 20 slots on antenna B. The command goes out
  13.5 s into the last slot of a block, after the FT8 audio ends. antenna-select holds a
  port change while the radio transmits.
- `run` records `ant-switch/state.selected` (the real port), the `radio/state.tx` edges and
  `freq_hz` to a JSONL session file. On the end, Ctrl-C or SIGTERM, it restores the band
  choice that was active at the start.
- `export` gets the spots from `https://horstreporter.kgbvax.net/api/history`, the
  PSKReporter archive, for the run window plus 10 minutes. A TX spot (others heard you)
  goes to the slot in which you transmitted. An RX spot (you heard others) goes to a slot
  in which you did not transmit. If the antenna changed in that slot, or the slot is not
  clear, antcompare drops the spot.
- `export` writes an HB9HIT import file and prints a summary over the stations that heard
  both antennas, overall, by distance and by direction. Each line names the stronger
  antenna (see "Summary" below). It refuses a session of a
  two-call `test`: `analyze` labels that session by call and also writes the HB9HIT file.

## Procedure

1. Put the radio on 40 m. The antenna-select source must be `auto`, so release any
   operator hold or manual stand-down first.
2. Start WSJT-X as usual and call CQ. Enable PSK Reporter spotting (File → Settings →
   Reporting), or there is no RX comparison. Set "Tx even/1st" and keep it. A block always
   ends with an odd slot (:15/:45), so every switch then falls at the end of a receive slot,
   about 2 s before your next transmission. If you transmit in the odd slots, `run` warns
   `switch comes right after your own TX`.
3. Start the run. The MQTT password comes from `MQTT_PASSWORD` or from
   `~/.config/stationa/mqtt-password`.

   ```bash
   cd antcompare && go run ./cmd/antcompare run -duration 90m -out tonight.jsonl
   ```

4. Wait at least 10 minutes after the run ends, because PSKReporter uploads arrive late.
   Then export:

   ```bash
   go run ./cmd/antcompare export -session tonight.jsonl -call DL9ET
   ```

5. Open https://hb9hit.com/ft8-compare/en/, click "⬆ Import" and select
   `tonight.hb9hit.json`. In "Comparison on common counterparts", set the reference to
   Vertical and the time tolerance to ±2 min.

Flags: `-a port3:Vertical -b "port6:Fan dipole"` select the antennas, `-block 20` sets the
slots per antenna, and `-band 40m` sets the band. `run` stops with an error if the radio is
not on the band, if antenna-select is not in `auto`, or if the band offers no such choice.

## Two-call test

```bash
cd antcompare
go run ./cmd/antcompare test -preflight-only          # the checks; nothing is sent
go run ./cmd/antcompare test -mode observe -duration 10m -upload-wait 0   # call changes and switching, no TX
go run ./cmd/antcompare test -duration 90m -tag night-1 -open             # the real test
```

`test` does the whole run in one command: preflight, 75auto session, warm-up, blocks,
cleanup, upload wait, analysis and report (the same store and report as `analyze`).

What you need first:

- 75auto runs on bwpc with `[remote] enabled = true`, `commands = "operate"`, and both calls
  of the test in `[remote] my_calls`, the configured call too (for example
  `my_calls = ["DL9ET", "DL9ET/P"]`; the cleanup sends `my_call` with the configured call).
  The default is empty, and 75auto then refuses `my_call` with `not allowed`. The rule set `antcompare.gess` and the `set-my-call` extension of wsjtx8 must be
  there.
- The signing key is in `~/.config/stationa/auto-op.key` (64 hex digits, also `-key`).
  antcompare never logs it.
- The operator is present: touch the 75AUTO page at the station before you start. Auto mode
  needs presence time for the whole test, and antcompare never extends it (see Safety).
- WSJT-X is set to "Tx even/1st". The MQTT password comes from `MQTT_PASSWORD` or
  `~/.config/stationa/mqtt-password`.
- The test calls are DL9ET on antenna A and DL9ET/P on antenna B. `/P` is a standard FT8 suffix,
  so a CQ of DL9ET/P carries the grid like a CQ of DL9ET, and PSKReporter knows the sender
  locator of both. Nonstandard calls such as DL9ET/A carry no grid, and the PSKReporter MQTT
  feed that horstreporter reads had no spot without a sender locator in a sample of 2026-12-02.
  Whether `/P` is allowed at the home station under the German amateur radio rules (AFuV) is for
  the operator to settle. QSOs are logged under the test call that was active.

Flags (defaults in brackets): `-call` [DL9ET] (the configured call of WSJT-X for regular
operation; the session must start on it and the cleanup goes back to it), `-call-a` [DL9ET],
`-call-b` [DL9ET/P] (empty = one call, the same barrier with the same call each time), `-a port3:Vertical`, `-b "port6:Fan dipole"`,
`-band 40m`, `-block 8` (slots per block: even, 6 or more), `-duration 90m` (the block loop),
`-warmup 3m`, `-upload-wait 12m` (at most; 0 = none), `-control calls` (control run: the antenna stays on A
and only the calls alternate), `-mode auto|observe`, `-no-autoop`, `-preflight-only`, `-wake`
(TCP poke to the shack PC when auto-op is offline), `-tag`, `-dir`, `-key`, `-rule-set`,
`-autoop-prefix muehle/hf/auto-op`, `-broker`, `-user`, `-password-file`, `-out`. On macOS
`test` runs `caffeinate -i -w <pid>` so the Mac stays awake.

`-mode observe` runs the same sequence (signed commands, call changes, antenna switching)
without TX. `-no-autoop` only switches the antenna in blocks, like `run`, for an RX test.

### The block protocol

TX is in even slots only. A block has N slots (default 8 = 2 min); b is the first slot of the
next block, an even slot.

| Slot | What happens |
|------|--------------|
| b-4 (even) | Last CQ of the old block. |
| b-3 (odd), +2.0 s | antcompare sends `my_call {"call":X,"port":P}`. 75auto refuses CQ from now on. At the end of the decode batch it defers (transmitting, QSO, decode to me) or halts TX and sets the call. |
| b-2 (even) | Guard slot, no TX. When `station.de_call == X`, antcompare sends the antenna-select choice for P at +13.5 s of the next even slot (b-2 when the change is in time). |
| b-1 (odd) | Receive on the new antenna. |
| b (even) | First CQ as X on antenna P. |

A deferred call change stretches the block: the switch then waits for +13.5 s of a later even
slot, where 75auto holds every CQ until the switch is at the port.

Labels: a TX spot of call A is antenna A and a TX spot of call B is antenna B, whatever its
time stamp. The time stamp only picks the block: the latest slot, at most 5 minutes before
the stamp, in which that call was transmitted. If the recorded port of that slot is not the
call's antenna, the spot is dropped and counted. A TX spot stamped more than 20 s after the end
of the test is dropped and counted, whatever its call: call A can be the configured call, and
after the test the station transmits under it again. RX spots carry the configured call (WSJT-X
reports to PSKReporter under it; the start event records it), so they are labelled by the port
of their receive slot, and in a control run by the call that was active in it.

### Safety

- antcompare sends only `start_session`, `end_session`, `my_call` and `stop`. The code
  refuses `touch`, `arm_cq`, `mode` and every other action before it publishes anything.
  antcompare never touches: it does not extend the operator presence.
- The run has to fit the presence time. After the start, antcompare checks that
  `presence_end_ms - now_ms` is at least warm-up + duration + 5 min. If not, it cleans up and
  stops. During the run it stops (and cleans up) when less than 2 min of presence is left.
  `start_session` carries `max_s` (warm-up + duration + 10 min and two blocks), so
  75auto ends the session itself if the Mac dies.
- The preflight sends nothing. It refuses to start when a session is already open (it never
  ends an operator's session), when the clock of 75auto is more than 1 s off, when there is no
  fresh `/beat`, when `commands` is not `operate`, or when the rule set is missing.
- The test stops on: a latched stop; auto-op unreachable for 30 s; the broker link down for
  60 s; a transmission in an odd slot ("set Tx even/1st"); a call change deferred for 4 min or
  failed twice; a refused `my_call`; the antenna switch not at the port 3 s after one retry;
  the third antenna halt or a safety halt; no transmission for 6 min; less than 2 min of
  presence left. It does not start blocks when WSJT-X does not show call A as the DE call
  after the start (`-call` must be the configured call).
- The cleanup always runs, after a normal end, an error, Ctrl-C and a panic: `my_call` with the
  primary call (the DE call of the first Status) and a wait of up to 30 s; `end_session` with 2
  retries, and `stop` as the last resort; a check that the DE call is the primary call; then the
  band choice that was active at the start comes back once the radio receives. A second Ctrl-C
  skips the upload wait and the analysis, never the cleanup. Without the cleanup the 75auto
  deadline (`max_s`) ends the session.
- If the test stops before its second block starts, only one antenna carried a block, so
  there is nothing to compare. Then `test` skips the upload wait and the analysis and keeps
  the session file.
- After a stop you can run the analysis later: `antcompare analyze -session <file>`.

The session file also holds what 75auto reported (call changes, transmitted periods, halts,
command results). The report counts deferred and failed call changes, halts and odd
transmissions in its data-quality notes.

## Limits

- The two antennas are not on the air at the same time. The 5-minute alternation and a
  long run average out the change in propagation. A split by time alone (for example 20
  minutes per antenna) showed a 3 dB difference in a test that came from propagation only.
- A switch command counts as station activity, so the idle standby does not start during
  a run.
- horstreporter spots carry no mode and no frequency. The export takes the frequency from
  the radio and sets the mode label from `-mode` (default FT8).

## Analyze, pool and runs

`analyze` keeps every run in a store directory and writes the statistics and an HTML
report. `pool` joins several stored runs. `runs` lists them.

```bash
go run ./cmd/antcompare analyze -session tonight.jsonl -call DL9ET -tag night-1 -open
go run ./cmd/antcompare analyze -run 20261130-1905-40m -refetch   # redo a stored run
go run ./cmd/antcompare pool -since 2026-11-01 -band 40m -open
go run ./cmd/antcompare runs [-reindex] [-tag T] [-band 40m] [-since 2026-11-01]
```

- `analyze -session F` copies the session into the store. If the same session content is
  already there (same SHA-256), it reuses that run. It fetches the horstreporter spots
  once and keeps them in `horst.json`. `-refetch` fetches again. It writes the HB9HIT file,
  `analysis.json`, `report.html` and `summary.txt`, and prints the summary and the report
  path. `-call` and `-loc` are stored in `meta.json`, so later `analyze -run` and `pool`
  need no flags. `-wire-az 135` is the azimuth of the B antenna's wire for the polar plot
  (a negative value leaves it out). `-open` opens the report with macOS `open`.
- `pool` selects runs with `-since`, `-tag` and `-band`, or by id with `-runs id,id`. It
  rebuilds each run from its stored session and spots, analyses them together and writes
  `<dir>/pooled-<timestamp>.html` (or `-out F`). Pairs never cross runs.
- `runs` prints id, start, band, tag and the TX and RX verdict of every stored run.
  `-reindex` rebuilds `index.json`.

### Summary

The summary names the antennas instead of A and B. Antenna A is the reference, antenna B
the compared one. A difference is always B minus A in dB, so a positive number means that
B is stronger. Every line also says which antenna is stronger. Example (A = Vertical,
B = Fan dipole):

```text
Antenna A: Vertical (port3), antenna B: Fan dipole (port6)
Calls: DL9ET on Vertical, DL9ET/P on Fan dipole
...
TX (who hears me): Vertical 1480 spots, Fan dipole 1622 spots
  312 stations heard on both antennas: Fan dipole stronger by 3.4 dB on average (median 3.0 dB); Fan dipole stronger at 215 stations, Vertical at 68 (by more than 0.5 dB)
  In the rows below: Fan dipole minus Vertical in dB, positive = Fan dipole stronger, negative = Vertical stronger.
  by distance:
    <500 km       114 stations   +4.6 dB (median  +3.0)  Fan dipole stronger
    >3000 km       21 stations   -1.2 dB (median  -0.8)  Vertical stronger
...
Overall (blocks paired close in time, 95% CI):
  TX (who hears me)  Fan dipole stronger by 3.5 dB (95% CI 2.8 .. 4.1 dB), 297 stations, 297 pairs: Fan dipole better
```

`runs` shows the verdicts in the same words, for example "Fan dipole stronger by 3.5 dB,
Fan dipole better". In the report, the difference charts show "▲ Fan dipole better" at the
top and "▼ Vertical better" at the bottom of the axis, in the colours of the two antennas.
Single stations, sector wedges, hour bars and block points have the colour of the
antenna that is stronger; a difference that rounds to 0.0 dB is grey. Where the axis is
too short for "Fan dipole − Vertical (dB)" the axis title is "difference (dB)", and chart
text shortens a long name with "…" (captions and tooltips keep the full name).

A difference that rounds to 0.0 dB reads "no difference", and its interval says the
direction: "no difference (95% CI -1.0 .. +0.9 dB, positive = Fan dipole stronger)". A
direction with no pairs prints "no data". An antenna without a label is named by its port
("port 3"), and without a port "A" or "B".

In a control run (`-control calls`, both calls on antenna A) the summary, the verdicts,
`runs` and the report name the calls instead of the antennas, for example "call DL9ET/P
stronger by 0.4 dB". The call effect (gamma, secondary call minus primary call) in the
report also names the calls.

Store directory: `-dir`, else `$ANTCOMPARE_DIR`, else `$XDG_DATA_HOME/antcompare`, else
`~/.local/share/antcompare`.

```text
<dir>/index.json              rebuilt from the meta.json files
<dir>/runs/<id>/session.jsonl the recorded session
              horst.json      the fetched spots (JSON array)
              hb9hit.json     HB9HIT import file
              analysis.json   statistics
              report.html     the report
              summary.txt     text summary
              meta.json       id, band, times, call, locator, antennas, tag, spot
                              counts, overall TX and RX estimate and verdict
```

Pairing: for each station, a block on A is paired with a block on B. For TX the two
blocks may be at most 3 blocks and 6 minutes (block mid-times) apart; for RX they must be
neighbours. With one callsign, PSKReporter lists a reporter's spot of that call only about
once in 20 minutes, so a run with 5-minute blocks gives few TX pairs (run1: 12 pairs from
98 stations that heard both antennas). The verdict needs 15 stations overall, and 8
stations and 12 pairs in a stratum; strata get no verdict while the overall estimate has
too few stations.

The run id is `YYYYMMDD-HHMM-<band>` from the start time in UTC, with `-2`, `-3` on a
collision. Every file is written to a temporary file first and then renamed.

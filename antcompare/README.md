# antcompare

antcompare runs an FT8 antenna A/B test on the station and exports the result for the
[HB9HIT FT8 Antenna Comparator](https://hb9hit.com/ft8-compare/en/). It is a command-line
tool for the operator. It is not a slot and not a service.

There are two ways to run it. `test` is the automatic one: it drives 75auto, changes the
test callsign (DL9ET on antenna A, DC2W on antenna B; DL9ET before and after) together with the antenna, waits for the
uploads and writes the report (see "Two-call test"). `run` and `export` are the manual way:
you keep one callsign and call CQ yourself. antcompare alternates the two antennas in blocks
of FT8 slots and records what the station did. Afterwards it gets the PSKReporter spots from
horstreporter and labels each spot with the antenna that was on the air in its slot. In the
two-call test, call A always goes with antenna A and call B with antenna B, so the sender
call of a TX spot alone gives its antenna; the time stamp only places the spot in a block.
`test` and `analyze` take RX (who I hear) from the WSJT-X decodes that 75auto records on
the shack PC, not from PSKReporter (see "RX from the 75auto decodes").

## How it works

- `run` sends the one-shot antenna-select band choice
  `{"choose":{"band":"40m","port":…}}` on `muehle/hf/antenna-select/cmd`. A block of 20
  slots (5 min) on antenna A follows a block of 20 slots on antenna B. The command goes out
  13.5 s into the last slot of a block, after the FT8 audio ends. antenna-select holds a
  port change while the radio transmits.
- `run` records `ant-switch/state.selected` (the real port), the `radio/state.tx` edges and
  `freq_hz` to a JSONL session file. On the end, Ctrl-C or SIGTERM, it restores the band
  choice that was active at the start. `run` refuses an existing `-out` file, so two runs
  never share one session file. If the Mac stops in the middle of a write (crash, power
  loss, full disk), the reader drops the cut-off last line with a warning and the events
  before it still import; a broken line in the middle of the file is still an error.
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
The session file marks the start of block 0 (event `block0`; older files have only the note
"block 0 starts at"). The analysis starts its blocks there, so the warm-up and the wait for
the block boundary are not part of block 0.

What you need first:

- 75auto runs on bwpc with `[remote] enabled = true`, `commands = "operate"`, and both calls
  of the test in `[remote] my_calls`, the configured call too (for example
  `my_calls = ["DL9ET", "DC2W"]`; the cleanup sends `my_call` with the configured call).
  The default is empty, and 75auto then refuses `my_call` with `not allowed`. The rule set `antcompare.gess` and the `set-my-call` extension of wsjtx8 must be
  there.
- The signing key is in `~/.config/stationa/auto-op.key` (64 hex digits, also `-key`).
  antcompare never logs it.
- The operator is present: touch the 75AUTO page at the station before you start. Auto mode
  needs presence time for the whole test, and antcompare never extends it (see Safety).
- WSJT-X is set to "Tx even/1st". The MQTT password comes from `MQTT_PASSWORD` or
  `~/.config/stationa/mqtt-password`.
- The test calls are DL9ET on antenna A and DC2W on antenna B, two standard calls. A CQ of
  either call carries the grid, and PSKReporter knows the sender locator of both.
  Nonstandard calls such as DL9ET/A carry no grid, and the PSKReporter MQTT feed that
  horstreporter reads had no spot without a sender locator in a sample of 2026-12-02. QSOs
  are logged under the test call that was active. Each call is queried on its own at
  horstreporter, so call B does not need the base call of call A.

Flags (defaults in brackets): `-call` [DL9ET] (the configured call of WSJT-X for regular
operation; the session must start on it and the cleanup goes back to it), `-call-a` [DL9ET],
`-call-b` [DC2W] (empty = one call, the same barrier with the same call each time), `-a port3:Vertical`, `-b "port6:Fan dipole"`,
`-band 40m`, `-block 8` (slots per block: even, 6 or more), `-duration 90m` (the block loop),
`-warmup 3m`, `-upload-wait 12m` (at most; 0 = none), `-control calls` (control run: the antenna stays on A
and only the calls alternate), `-mode auto|observe`, `-no-autoop`, `-preflight-only`, `-wake`
(TCP poke to the shack PC when auto-op is offline), `-tag`, `-dir`, `-key`, `-rule-set`,
`-autoop-prefix muehle/hf/auto-op`, `-broker`, `-user`, `-password-file`, `-out`,
`-recordings-host iotte@bwpc`, `-recordings-dir C:/Users/iotte/75auto/recordings`. On macOS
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
| b-2 (even) | Guard slot. When `station.de_call == X` in a receive slot with at least 4 s left, antcompare sends the antenna-select choice for P at once, so the CQ in b-2 goes out as X on P. Otherwise it sends the choice at +13.5 s of the next even slot (b-2 when the change is in time), and b-2 has no TX. |
| b-1 (odd) | Receive on the new antenna. |
| b (even) | CQ as X on antenna P. |

A deferred call change, for example during a QSO, delays the switch. The old block then runs
longer. The new block still gets its full length: after a late switch, the next call change
comes one full block after the request, plus the delay rounded up to an even number of slots,
and all later blocks move by the same number of slots. Each block thus gets N/2 CQ slots. A
switch at +13.5 s of the guard slot (75auto confirmed the call late in the request slot) moves
the grid by 2 slots without a note; a longer delay logs "antenna switch N slots late, the later
blocks move by N slots". A QSO therefore never shortens the block of the other antenna. Near the
end of the run, a block that cannot get its full length is not started; the current block runs
on to the end. Only a deferral of the last change can still shorten the last block.

Labels: a TX spot of call A is antenna A and a TX spot of call B is antenna B, whatever its
time stamp. The time stamp only picks the block: the latest slot, at most 5 minutes before
the stamp, in which that call was transmitted. If the recorded port of that slot is not the
call's antenna, the spot is dropped and counted. A TX spot stamped more than 20 s after the end
of the test is dropped and counted, whatever its call: call A can be the configured call, and
after the test the station transmits under it again. RX comes from the own decodes (see "RX
from the 75auto decodes"): each decode is labelled by the port of its own period, and in a
control run by the call that was active in it. Without decodes, RX comes from the PSKReporter
spots of the configured call (WSJT-X reports under it; the start event records it).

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
- Right after the 75auto session ends, before the upload wait (powerseq can put the shack PC
  to sleep later), `test` copies the decodes of the run from the shack PC and keeps them
  next to the session file (`<session>.decodes.json`). `analyze -session` takes them from
  there. If the copy fails, `test` logs a warning and `analyze` tries again.

The session file also holds what 75auto reported (call changes, transmitted periods, halts,
command results). The report counts deferred and failed call changes, halts and odd
transmissions in its data-quality notes.

## Running on scmino

You can run `test` on scmino instead of the Mac, for example when you are away from the Mac.
The test then keeps running when the ssh session to scmino ends. The run store and the
reports are in `~/.local/share/antcompare` on scmino. That store is separate from the
store on the Mac.

One-time setup (done on 2026-12-02):

- The secrets `auto-op.key` and `mqtt-password` are in `~/.config/stationa` on scmino,
  mode 0600. Copy them with scp, never on the command line.
- scmino has an ssh key (`~/.ssh/id_ed25519` of the user `io`). Its public key is in
  `C:\ProgramData\ssh\administrators_authorized_keys` on bwpc, because `iotte` is an
  administrator there. antcompare uses this login to copy the 75auto recordings.
- The user `io` has lingering on (`loginctl enable-linger io`), so a user unit keeps
  running after the logout.

To install or update antcompare on scmino, run this on the Mac:

```bash
scripts/deploy-scmino.sh
```

To start a test, touch the 75AUTO page first (the phone works), then run on scmino:

```bash
~/antcompare/start-test.sh -tag night-1
```

`start-test.sh` starts `antcompare test` as the transient user unit `antcompare-test`. It
gives its arguments to `antcompare test` and writes the output to
`~/antcompare/logs/test-<UTC time>.log`. `systemctl --user stop antcompare-test` stops the
test, and the cleanup runs as after Ctrl-C. `-open` has no effect on scmino. Copy the
report to read it, for example:

```bash
scp io@scmino:.local/share/antcompare/runs/<run>/report.html .
```

antcompare copies the recordings with `scp -O` (the legacy scp protocol) and compares the
size of the copy with the size on bwpc. In its default SFTP mode, the scp of OpenSSH 9.2 on
scmino stops after 204800 bytes of a file from the Windows ssh server and still reports
success.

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
go run ./cmd/antcompare analyze -run 20261202-1150-40m -recording 75auto-20261202-115049.jsonl
go run ./cmd/antcompare pool -since 2026-11-01 -band 40m -open
go run ./cmd/antcompare runs [-reindex] [-tag T] [-band 40m] [-since 2026-11-01]
```

- `analyze -session F` copies the session into the store. If the same session content is
  already there (same SHA-256), it reuses that run. It fetches the horstreporter spots
  once and keeps them in `horst.json`, and the 75auto decodes in `decodes.json` (see "RX
  from the 75auto decodes"). `-refetch` fetches both again. It writes the HB9HIT file,
  `analysis.json`, `report.html` (English), `report.de.html` (German) and `summary.txt`, and
  prints the summary and the report paths. `-call` and `-loc` are stored in `meta.json`, so later `analyze -run` and `pool`
  need no flags. `-wire-az 135` is the azimuth of the B antenna's wire for the polar plot
  (a negative value leaves it out). `-open` opens the report with macOS `open`.
- `pool` selects runs with `-since`, `-tag` and `-band`, or by id with `-runs id,id`. It
  rebuilds each run from its stored session and spots, analyses them together and writes
  `<dir>/pooled-<timestamp>.html` (or `-out F`), the German report next to it as
  `pooled-<timestamp>.de.html` (`F` with `.de` before the extension). Pairs never cross runs.
  Only runs with the same band, the same A and B ports and the same control mode are pooled:
  a control run measures the call effect, and a run with A and B swapped has differences of
  the other sign. With the filters, `pool` keeps the largest such set (on a tie, the set of
  the first run), skips the others and names them in the log and the output. With `-runs`,
  a mixed set is an error.
- `runs` prints id, start, band, tag and the TX and RX verdict of every stored run.
  `-reindex` rebuilds `index.json`.

### RX from the 75auto decodes

PSKReporter lists a station that I hear only about once in 20 minutes (run
20261202-1150-40m: at least 1185 s between two reports of the same station, median about
23 min). With 2-minute blocks, no station is then heard on both antennas in neighbouring
blocks, and RX gets no pairs. So RX comes from the WSJT-X decodes:

- 75auto writes one recording per session on the shack PC,
  `C:/Users/iotte/75auto/recordings/75auto-YYYYMMDD-HHMMSS.jsonl` (UTC start time). Its
  `wsjtx` lines hold the raw WSJT-X UDP datagrams. antcompare reads the Decode messages
  (type 2; replays and off-air decodes are skipped) and the dial frequency of the Status
  messages (type 1).
- Choice of the recordings: the newest one that started at or before the run start + 2 min,
  and every later one that started before the run end (75auto restarted). antcompare lists
  them with `ssh` and copies them with `scp` (key authentication, no prompt) to a temporary
  folder. It keeps only the decodes of the run window in `decodes.json`, never the full
  recording (about 100 MB per hour).
- The sender of a decode is the counterpart: `CQ [modifier] CALL [GRID]` gives CALL,
  `TO FROM [GRID|report|RRR|RR73|73]` gives FROM. Hashed calls (`<...>`), free text,
  telemetry and Fox/Hound messages give no sender. Own calls are not counterparts.
- Each decode carries its period start, so it is labelled with exactly that period: no own
  transmission in it, the port stable over the FT8 signal (start to +13.2 s), and the
  period in a block of the same side. A decode on another band (Status dial frequency) is
  dropped. A station counts once per period (a second decode of it in the same period, a
  multi-stream reply or a re-decode, is dropped), and low-confidence decodes are dropped.
  The locator comes from a grid that the station sent in the run, else from a
  PSKReporter RX spot of it, else the station has no location.
- With decodes, the PSKReporter RX spots are not used for RX (the summary counts them). TX
  still comes from PSKReporter. The timing histogram of the report has no RX part: a decode
  has no report time stamp.
- The summary, the verdict lines, the report (RX verdict and notes) and `meta.json`
  (`rx_source`: `decodes` or `pskreporter`) say where RX came from. The HB9HIT file holds the
  decode-based RX spots with `src` `antcompare-75auto-decode`.

Flags of `analyze`: `-recordings-host` [iotte@bwpc], `-recordings-dir`
[C:/Users/iotte/75auto/recordings], `-recording F` (a local recording instead of ssh, for
example a copy for an offline analysis; comma-separated or repeated; read again on every
analyze), `-rx-source auto|pskreporter` [auto] (`pskreporter` = RX from PSKReporter only,
the old way).

Fallback: when the shack PC is not reachable (for example asleep), no recording covers the
run, or the recording has no decodes in the window, the analysis does not fail. RX then
comes from PSKReporter, and the log, the summary and the report notes say so and why.
`decodes.json` is then not written, so the next `analyze` tries again. When
`analyze -refetch` cannot fetch again but the run has a `decodes.json`, it logs a warning
and keeps using the cached decodes. ssh and scp give up after about 60 s without an
answer (a PC that goes to sleep during the copy). `analyze` logs the names of the
recordings it copies and warns when the first one started more than 1 h before the run
(probably not the run's session; it is copied in full). `pool` uses the
stored `decodes.json` of each run; older runs without one use the PSKReporter RX spots.

### Summary

The summary names the antennas instead of A and B. Antenna A is the reference, antenna B
the compared one. A difference is always B minus A in dB, so a positive number means that
B is stronger. Every line also says which antenna is stronger. Example (A = Vertical,
B = Fan dipole):

```text
Antenna A: Vertical (port3), antenna B: Fan dipole (port6)
Calls: DL9ET on Vertical, DC2W on Fan dipole
...
RX: WSJT-X decodes from the 75auto recording (5120 decodes in RX slots)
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
  RX (who I hear)    Fan dipole stronger by 2.6 dB (95% CI 1.5 .. 3.7 dB), 90 stations, 128 pairs: Fan dipole better
  RX: WSJT-X decodes from the 75auto recording (1050 decodes in RX slots)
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
`runs` and the report name the calls instead of the antennas, for example "call DC2W
stronger by 0.4 dB". The call effect (gamma, secondary call minus primary call) in the
report also names the calls.

Store directory: `-dir`, else `$ANTCOMPARE_DIR`, else `$XDG_DATA_HOME/antcompare`, else
`~/.local/share/antcompare`.

```text
<dir>/index.json              rebuilt from the meta.json files
<dir>/runs/<id>/session.jsonl the recorded session
              horst.json      the fetched spots (JSON array)
              decodes.json    the own WSJT-X decodes of the run window (75auto recording)
              hb9hit.json     HB9HIT import file
              analysis.json   statistics
              report.html     the report (English, links to the German one)
              report.de.html  the report in German
              summary.txt     text summary
              meta.json       id, band, times, call, locator, antennas, tag, spot
                              counts, RX source, overall TX and RX estimate and verdict
```

Pairing: for each station, a block on A is paired with a block on B. For TX the two
blocks may be at most 3 blocks and 6 minutes (block mid-times) apart; for RX they must be
neighbours. With one callsign, PSKReporter lists a reporter's spot of that call only about
once in 20 minutes, so a run with 5-minute blocks gives few TX pairs (run1: 12 pairs from
98 stations that heard both antennas). For RX the decodes give many observations per block
(run 20261202-1150-40m: 5120 decodes in RX slots, 837 pairs from 251 stations). The verdict needs 15 stations overall, and 8
stations and 12 pairs in a stratum; strata get no verdict while the overall estimate has
too few stations.

The run id is `YYYYMMDD-HHMM-<band>` from the start time in UTC, with `-2`, `-3` on a
collision. Every file is written to a temporary file first and then renamed.

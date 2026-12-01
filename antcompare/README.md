# antcompare

antcompare runs an FT8 antenna A/B test on the station and exports the result for the
[HB9HIT FT8 Antenna Comparator](https://hb9hit.com/ft8-compare/en/). It is a command-line
tool for the operator. It is not a slot and not a service.

You keep one callsign. antcompare alternates the two antennas in blocks of FT8 slots and
records what the station did. Afterwards it gets the PSKReporter spots from horstreporter
and labels each spot with the antenna that was on the air in its slot.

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
- `export` writes an HB9HIT import file and prints a summary: B minus A over the stations
  that heard both antennas, overall, by distance and by direction.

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

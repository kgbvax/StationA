# OM Power amplifier remote protocol (OM2000A+, LAN)

This document describes the remote-control protocol of the OM Power OM2000A+ linear
amplifier. It is the reference for `ompower-pa-bridge`. The vendor publishes no protocol
document. All content here comes from static analysis of the vendor's Windows program.

## Source and confidence

The source is "HF PA_Manager" version 3.41, the free remote program from om-power.com.

| Item | Value |
|------|-------|
| Installer | `HF_PA_Manager_v3.41-setup.exe`, SHA-256 `c69ec8d7c37622de7f06f6fe3cfe2ed89205470181f965e0eb919b1ebe1066a7` |
| Installer format | Gentee CreateInstall, GEA 2.0 archive at file offset `0x2092F` |
| Program | `AmpMan.exe`, .NET Framework 4 (VB.NET), assembly "Amplifier Manager 3" 3.41.0.0, SHA-256 `3599d3569d32f995ab67adebe2d6876ba48e95ad5bc0e75d7bb3ec6370e7ff5e` |
| Method | Unpacked without execution, disassembled to IL with `monodis`, read by hand (2026-12-21) |

The analysis is static. On 2026-12-27 the bridge confirmed the login, the status snapshot,
`INFO`, `T` and `F` on the wire. On 2026-12-28 `O` (toggle) and `Y` (power on) were confirmed.
`Z` (power off) was confirmed on the same day. The meter frame is not confirmed yet. The program shows
what it sends and what it accepts. It does not show every reply the amplifier can send. Each
section marks inferred meanings as "inferred". Before the bridge sends a state-changing
command to the real amplifier, you must make sure that the command does what this document
says. Use a packet capture of HF PA_Manager against the amplifier for this check.

Decompilation was done for interoperability with the user's own amplifier (EU Directive
2009/24/EC, article 6). This document contains no vendor code.

## Transport

The amplifier has a Lantronix XPort (an Ethernet-to-serial module) on its LAN port.

| Port | Use |
|------|-----|
| TCP 10001 | Data tunnel to the amplifier controller. The bridge uses only this port. |
| TCP 9999 | XPort configuration menu (telnet). HF PA_Manager can read and write the XPort serial configuration here. The bridge must never use this port. |

The factory IP address is `192.168.1.211` for the OM2000A+ (`192.168.1.222` for the
OM2000+). The XPort-to-controller serial link runs at 230400 baud. HF PA_Manager writes that
value through port 9999.

HF PA_Manager does not control the amplifier through a serial port. Its COM-port code is a
CAT pass-through from a transceiver to the amplifier. The DB9 "PC" port on the amplifier
possibly speaks the same protocol, but this analysis does not show it.

The XPort accepts one tunnel connection. While HF PA_Manager was connected, it refused a second
client with "connection refused" (seen on 2026-12-27).

## Framing

Commands from the PC are ASCII. Most commands are one character with no terminator.

Replies from the amplifier are ASCII tokens. Each token ends with `;`. One TCP read can hold
several tokens. HF PA_Manager matches each known token, removes it from the buffer, and
continues with the rest. The amplifier also sends tokens without a request, for example
`PTTON;` when the transceiver keys.

The fast meter reply is the one binary frame. See "Fast meter frame".

## Connect sequence

HF PA_Manager runs this sequence after the TCP connect (method `CheckStatus`):

1. Wait 500 ms. Read any data that the amplifier sent.
2. If the data matches `^\n\rPassword \? $`, stop. The XPort has a telnet password, and the
   program cannot continue.
3. If the data ends with `HVF;`, stop. The amplifier reports a high-voltage fault (residual
   high voltage on the anode).
4. If the data ends with `HF;` (hard fault), send `^`. Wait for `OK;`, then wait 6.8 s.
5. Send `C`. Wait for `CON;`. Repeat up to 3 times.
6. Send `?`. Wait for the status token `ST…;` (see "Status snapshot").
7. If the status shows manual tuning, send `&` and wait for `LO<n>;TU<n>;`.
8. Send `1` and wait for `INFO:…;` (see "Amplifier info").
9. Start the poll timers (see "Polling").

To end the session, HF PA_Manager sends `J` and then `C` (inferred: `C` toggles the remote
session, `J` gives frequency control back to the transceiver).

## Status snapshot (reply to `?`)

Pattern: `ST([^;]{1})(\d)(\d)(\d)([01-])([^;]{0,51});`

| Group | Meaning |
|-------|---------|
| 1 | Antenna number, one character `0`–`9` or `A` (hex 0–10). `F` means no antenna. |
| 2 | PA power: `1` = on. |
| 3 | Mode: `1` = operate, `0` = standby. |
| 4 | PTT: `1` = transmitting. |
| 5 | Tuning mode: `1` = manual tuning active (inferred), `0` = automatic, `-` = not applicable. |
| 6 | Antenna name, up to 51 characters. |

## Amplifier info (reply to `1`)

Pattern:
`INFO:(\d+),(<type>),((<text>),)?(\d+\.\d+)[a-zA-Z]*,([-]?\d+)(,([A-Z0-9 +]+))?;`

The fields are, in order: a number (inferred: serial number), the amplifier type (for example
`OM2000A+`), an optional text field, the firmware version, the operating hours, and an
optional feature list. A negative operating-hours value means an EEPROM problem. HF
PA_Manager logs it as an error.

The OM2000A+ of this station (firmware 04.30) replied `INFO:1808,2302012,0,04.30,522770;` on
2026-12-27. The type field holds a number, not a type name, so the bridge keeps the configured
model. It is not known which of the numbers 1808 and 2302012 is the serial number. The last
value rose from 522769 to 522771 in 125 seconds, so its unit is minutes (inferred), not hours.

The firmware version selects the fast meter frame length. The program keeps it in
`PAVersion`, which is `-1` when the version is unknown.

## Polling

| Timer | Interval | Sends | Expected replies |
|-------|----------|-------|------------------|
| Slow | 1000 ms | `#` when idle. When the PA is on: `F` and `&` (manual tuning only), with 120 ms gaps | Frequency `FR…;`, `LO…;TU…;`, temperature `TE…;`, voltages, status events |
| Fast | 250 ms | `I` while transmitting | Fast meter frame |

At connect the program also sends `F`, `T` and `&` once, with 20 ms gaps. `T` returns the
temperature (inferred).

## Fast meter frame (reply to `I`)

The frame is binary. It starts with `=` (0x3D) and ends with `;` (0x3B).

| Byte | Field | Decoding |
|------|-------|----------|
| 0 | start | `=` |
| 1, 2 | PO forward power | `b2 * 256 + b1` W |
| 3 | PR reflected power | `b3 * 2` W |
| 4 | PI input (drive) power | `b4` W |
| 5 | IS screen-grid current | signed 8 bit (two's complement), mA |
| 6, 7 | FR frequency | `b7 * 256 + b6` kHz |
| 8 | IP plate current | `b8 * 10` mA on the OM2000A+ (scale 20 on large models). Only present when the firmware version is known. |
| 8 or 9 | end | `;` |

HF PA_Manager converts the frame to text tokens and parses those:
`PO<w>,PR<w>,PI<w>.0;IS<ma>;FR<khz>;IP<ma>;`.

## Reply tokens

| Token | Meaning | Unit or decoding |
|-------|---------|------------------|
| `PO<n>,PR<n>,PI<n.n>;` | Forward, reflected and input power | W. HF PA_Manager computes SWR from PO and PR, and gain as `10*log10(PO/PI)` dB. |
| `IP<n>;` | Plate (anode) current | mA. Shown as A (`n/1000`). |
| `IS<n>;` | Screen-grid current | mA, can be negative |
| `IG<n>;` | Control-grid current | shown as `n/10` (unit not confirmed) |
| `UH<n.n>;`, `UHA`, `UHB` | High voltage (B: second tube on large models) | kV (inferred from the `0.0` format) |
| `UG<n>;`, `UGA`, `UGB` | Grid voltage | V (inferred) |
| `UP<n>;`, `UM<n>;`, `US<n>;` | Supply voltages (inferred: plus rail, minus rail, screen) | V. `US` has a scale factor of 100 in the code. |
| `TE<n>;` | Temperature | `n / 2` °C. Values outside 0–127.5 °C are ignored. |
| `FR<n>;` or `FR:<n>;` | Operating frequency | kHz |
| `FA<8–12 digits>;` | Frequency in Kenwood CAT form | Hz |
| `AN<a><name>;` | Antenna change | `<a>` as in the status snapshot |
| `LO<n>;`, `TU<n>;`, `OT<n>;` | Load and tune capacitor positions, optimal tune value | shown as `n/10` |
| `OPERATE;` | Mode is operate | |
| `STBY;` | Mode is standby | |
| `PTTON;`, `PTTOFF;` | Transmit starts or stops | |
| `PAON;`, `PAOFF;` | PA power on or off | |
| `WA<n>;` | Warm-up countdown after power on | seconds until operational |
| `COON;`, `CO<n>;`, `CT<n>;` | Cool-down started, seconds left, cool-down temperature | |
| `FA<1–15>;` | Fault with code 1–15 | See "Fault and warning codes" |
| `WG<1–99>;` | Warning with code | The same codes as `FA` |
| `HF;` | Hard fault. Reset with `^`. | |
| `HVF;` | High-voltage fault (residual high voltage) | Do not reset remotely. |
| `FERROR;` | Soft-start error after power up | Contact the manufacturer. |
| `OK;` | Hard-fault reset accepted | |
| `CON;` | Remote session accepted | |
| `COFF;` | Remote session closed (inferred) | Seen directly after the TCP connect. |
| `MAN;`, `AUTO;`, `AUTO:<text>;` | Manual tuning, automatic tuning, automatic tuning progress text | |
| `SAVE;`, `SAVE USER;`, `SAVE DEFAULT;`, `ESC;`, `AUTOESC;`, `STOP;`, `AGAIN;` | Tuning results and tuning control echoes | |
| `BADPSW;` | Wrong admin password | |

Note that `FA` has two meanings: `FA` with 1–2 digits is a fault code, and `FA` with 8–12
digits is a frequency.

## Fault and warning codes

`FA` and `WG` use the same code table. It comes from HF PA_Manager 3.41 (static analysis,
2027-01-02). The causes come from the OM2000A+ user manual (2024-02-23), in the
warning and fault table before section 7.12.

| Code | Meaning | Usual cause or action |
|------|---------|-----------------------|
| 1 | Output power is too high | Reduce the input power |
| 2 | Reflected power is too high | Examine the antenna, reduce the power |
| 3 | Input power is too high | Reduce the input power |
| 4 | Plate current is too high | Too much drive, wrong tuning or wrong EBS setting |
| 5 | Plate voltage is low | Examine the fuses on the HV board |
| 6 | Screen current is too high | Too much drive, wrong tuning, or no plate voltage (plate fuse) |
| 7 | Screen voltage is low | Examine fuse F5 (HV supply board) and fuse F1 (screen board) |
| 8 | Grid current is too high | Too much drive |
| 9 | Grid voltage is low | Examine fuse F4 on the SW ON board |
| 10 | Heating voltage is out of limits | Normal is 9 V ± 0.5 V. Examine the primary voltage setting of the transformer |
| 11 | SWR is too high | Limits: SWR 3 for a warning, SWR 5 for a fault |
| 12 | Gain is low | Wrong tuning |
| 13 | PA temperature is high | Examine the airflow |
| 14 | Mains voltage is low | Examine the mains and the nominal mains setting |
| 15 | Blower is not rotating | Examine the main blower |

After a fault, the amplifier blocks transmission for about 1 s and then tries again. After 3 faults
in 10 s it goes to standby.

## Commands

All commands are single ASCII characters unless the table says otherwise.

| Command | Action in HF PA_Manager | Notes |
|---------|-------------------------|-------|
| `Y` | PA ON button. Starts the warm-up when the PA is off. | Power on confirmed: the PA answers `WA180;` and counts down once per second. The button also sends `Y` during a cool-down. It does not switch off. |
| `Z` | PA ON button while the PA is on or warms up | Power off, confirmed from operate: the PA goes to standby, counts `CO10;` down to 1 and switches off. |
| `O` | OPERATE button | Toggle, confirmed: the PA answers `STBY;` or `OPERATE;` within about 60 ms. No separate standby command was found. |
| `C` | Connect and disconnect the remote session | Reply `CON;` on connect |
| `?` | Read the status snapshot | Reply `ST…;` |
| `1` | Read the amplifier info | Reply `INFO:…;` |
| `I` | Read the fast meter frame | Binary reply |
| `#` | Slow poll when idle | |
| `F` | Read the frequency | |
| `T` | Read the temperature (inferred) | |
| `&` | Read the load and tune values | Reply `LO…;TU…;` |
| `^` | Reset a hard fault | Reply `OK;` |
| `H` | Read the last faults list | |
| `G` | Read the last warnings list | |
| `A`, `B` | Antenna up, antenna down | |
| `X`, `W` | Band up, band down | |
| `V`, `U` | Segment up, segment down | |
| `L`, `M` | Automatic tuning, manual tuning | |
| `>`, `<` | Tune capacitor up, down (manual tuning) | |
| `+`, `-` | Load capacitor up, down (manual tuning) | |
| `S`, `*` | Save tuning values, exit tuning | |
| `7`, `8`, `9` | Automatic tuning: default, stop, again | |
| `R`, `J`, `K` | Frequency source: remote (PC), transceiver, manual | |
| `=` + text | Send a manual frequency | Format not decoded |
| `$`, `%` + text | Read and write the antenna names and settings | Write format: `ANTENNA 1,…,ANTENNA 10,1023,…,0;` |
| `2` | Read the auxiliary fan settings | |
| `P`, `N`, `Q` | Admin password: send, set new, reset | Not needed by the bridge |

## What the bridge needs

The station PA slot (`muehle/hf/pa`, see `../../docs/station-integration-model.md` §7.1)
needs mode, band, keyed state, forward and reflected power, temperature, SWR and fault. This
protocol supplies all of them:

- Mode and PA power: `ST…;` at connect, then `OPERATE;`, `STBY;`, `PAON;` and `PAOFF;` events.
- Keyed state: `PTTON;` and `PTTOFF;`.
- Power, SWR, currents: the fast meter frame while transmitting.
- Band: from `FR<kHz>;`.
- Temperature: `TE<n>;`.
- Fault: `FA<n>;`, `WG<n>;`, `HF;`, `HVF;`, `FERROR;`.

## Open points

These points need a packet capture against the real amplifier:

1. Find out if a separate standby command exists.
2. Find out how long the cool-down takes with a hot PA, and if `Z` cancels the warm-up. On 2026-12-27 one `Y`
   was sent at 21:36 in standby with the PA on. No reply came, and the status still showed power on
   32 seconds later. The operator then switched the PA off at a switch. So `Y` is not confirmed for power off.
   On 2026-12-28 one `Y` with the PA off started the 180 s warm-up. During the warm-up, `ST` shows
   power `0`. After it, the PA went to standby.
3. Find the reply to `#` on the wire. (`T` returns `TE57;` and `F` returns `FR7150;`, seen on 2026-12-27.)
4. Find out if the DB9 PC port speaks this protocol.

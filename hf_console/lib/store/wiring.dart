import 'dart:convert';

import 'ant_mode.dart' show nudgeOverride;

// Port→name map. Source of truth is antennaselect/config.example.toml [wiring_map].
// port2 is not wired at Mühle, so it is omitted from the UI. port3 carries the
// passive 40 m Vertical.
const antennaMap = {
  'off': 'GND',
  'port1': 'Dummy',
  'port3': 'Vertical',
  'port4': 'Ultrabeam',
  'port5': 'Port 5',
  'port6': 'Fan dipole',
};

// Band → the switch ports meant for that band (default first, then the
// alternates the operator may choose). Mirrors antennaselect
// config.example.toml [band_policy.bands] + [band_policy.alternates]; a band
// not listed goes to the fallback (fan dipole via the ATU). In auto the
// console offers only these ports for the radio's band.
const bandAntennaPorts = {
  '6m': ['port4'],
  '10m': ['port4'],
  '12m': ['port4'],
  '15m': ['port4'],
  '17m': ['port4'],
  '20m': ['port4'],
  '30m': ['port3', 'port6'],
  '40m': ['port3', 'port6'],
  '60m': ['port6'],
  '80m': ['port6'],
};
const bandAntennaFallback = ['port6'];

/// The ports meant for [band], or null when the band is unknown (no filter).
List<String>? antennaPortsForBand(String? band) {
  if (band == null || band.isEmpty || band == 'unknown') return null;
  return bandAntennaPorts[band] ?? bandAntennaFallback;
}

// Which /cmd topics are retained per the real bus policy.
const cmdRetain = {
  'muehle/power/psu-13v8': true,
  // Antenna-side Shelly plug (HF + UHF rotators, Ultrabeam controller) —
  // same set_power steady state as the PSU plug.
  'muehle/power/antennas': true,
  // Shack PC (bwpc) mains plug — same set_power steady state. powerseq
  // switches it on at cold start and off at the end of the manual stop,
  // after bwpc shut down (PC PWR toggle).
  'muehle/power/shack-pc-mains': true,
  'muehle/hf/switch': true,
  'muehle/hf/pa-arm': true,
  'muehle/hf/ant-ctrl': true,
  'muehle/hf/ant-switch': true,
  'muehle/hf/antenna-select': true,
  // beamsteer smart-rotation toggle — retained steady state, so
  // enable/disable survives a beamsteer restart.
  'muehle/hf/beam-steer': true,
  // Antenna mode (antmode) — retained but one-shot, like hf/ant-ctrl:
  // antmode applies set_ant_mode / repark / dismiss_suggestion and then
  // clears the retained topic, so a command sent during a short antmode
  // restart is applied once it is back (within its 30 s `ts` window), and
  // never replayed after that.
  'muehle/hf/ant-mode': true,
  // one-shot
  'muehle/hf/pa': false,
  'muehle/hf/rotator': false,
  'muehle/hf/tuner': false,
  'muehle/hf/power-seq': false,
  'muehle/hf/radio': false, // DVK play/stop are one-shot
  // Shack PC agent (bwpc): `sleep` is one-shot — a retained sleep would put
  // the PC straight back to sleep every time it wakes and reconnects.
  'muehle/power/shack-pc': false,
  // Sat rotators (spid-ercm-rotator-bridge) — one-shot per KTD13: a stale
  // retained or queued goto must never replay against real antennas.
  'muehle/uhf/az-rotator': false,
  'muehle/uhf/el-rotator': false,
  // pol-ctrl (m5stamp-pol-ctrl) — retained steady state, the actuator
  // exception (KTD13's deliberate contrast with the one-shot rotators
  // above): a retained set_pol re-applies the operator's last intent after
  // a controller reboot or broker reconnect.
  'muehle/uhf/pol-ctrl': true,
  // uhf/radio (icom9700-radio-bridge) — one-shot across the whole action
  // set (receive-only posture, 2026-09: audio_on/audio_off/power_on/
  // monitor_on/monitor_off). A stale queued demand must never re-fire
  // into a fresh session; the bridge clears the topic after every
  // execute-or-reject.
  'muehle/uhf/radio': false,
  // 75auto (auto-op): one-shot signed commands. 75auto drops a retained
  // command, and each command carries its own ts and cmd_id, so a retained
  // copy would only sit on the broker.
  'muehle/hf/auto-op': false,
};

String cmdTopic(String slot) => 'muehle/$slot/cmd';

/// Every deployed slot this console monitors — the HF + power + UHF device
/// slots from the station model (see ../docs/station-integration-model.md;
/// TBD/precision slots and host-liveness nodes are excluded until they
/// exist). The offline list also reports these when the console has never
/// heard anything from them — a dead-since-boot or undeployed service must
/// not be invisible just because it never published a retained state.
const expectedSlots = [
  'muehle/power/psu-13v8',
  'muehle/power/antennas',
  'muehle/power/shack-pc-mains',
  'muehle/power/shack-pc',
  'muehle/hf/radio',
  'muehle/hf/ant-ctrl',
  'muehle/hf/ant-switch',
  'muehle/hf/switch',
  'muehle/hf/pa-arm',
  'muehle/hf/antenna-select',
  'muehle/hf/beam-steer',
  'muehle/hf/ant-mode',
  'muehle/hf/pa',
  'muehle/hf/rotator',
  'muehle/hf/tuner',
  'muehle/hf/power-seq',
  'muehle/hf/discovery',
  'muehle/uhf/pol-ctrl',
  'muehle/uhf/az-rotator',
  'muehle/uhf/el-rotator',
  'muehle/uhf/radio',
];

/// Accessory slots, treated like the antenna cam (`muehle/hf/vhfcam`): not in
/// [expectedSlots], and their device side being down is a normal state, not
/// a station fault. `uhf/sat-track` fronts the OscarWatch tracker app on the
/// shack PC — closing OscarWatch flips device_online false and sets
/// /state.error, which must not land on the faults bar. A dead bridge
/// (/status offline) is still reported like any other.
///
/// `hf/auto-op` is 75auto on bwpc. It is off by default, and bwpc sleeps, so
/// its silence is a normal state. The faults bar also hides its bridge-down
/// row while the shack PC is asleep.
const optionalSlots = {'muehle/uhf/sat-track', 'muehle/hf/auto-op'};

String cmdPayload(String action, dynamic value) =>
    jsonEncode({'action': action, 'value': value});

// --- Power & station ---------------------------------------------------------

String powerSetPayload(String onOff) => cmdPayload('set_power', onOff);

String powerSeqStartPayload() => jsonEncode({'action': 'start'});
String powerSeqStopPayload() => jsonEncode({'action': 'stop'});

/// The 75AUTO start: powerseq brings the station up if needed, then wakes
/// bwpc and starts the digimode programs. [requester] is the device id of
/// this console; powerseq echoes it in `/state.chain`, so only the device
/// that asked sends the signed session start. Publish it not retained.
String powerSeqAutoStartPayload(String requester) => jsonEncode({
      'action': 'auto_start',
      'value': {'requester': requester},
    });

/// The steps of the `auto_start` chain in order, as powerseq names them in
/// `/state.chain.step`.
const powerSeqChainSteps = ['station', 'bwpc', 'aethersdr', 'wsjtx', '75auto'];

/// `/state.chain` of powerseq: the progress of the last `auto_start`. A
/// refused `auto_start` also writes it, as `failed` with the reason in
/// [fault]. Two records with the same fields are equal.
class PowerSeqChain {
  /// `running`, `ready`, or `failed`.
  final String state;

  /// The step that runs, or the step that failed.
  final String step;
  final String fault;
  final String requester;

  /// The time of the record, as powerseq sends it. Compared only for
  /// equality.
  final Object? ts;

  const PowerSeqChain({this.state = '', this.step = '', this.fault = '', this.requester = '', this.ts});

  bool get running => state == 'running';
  bool get ready => state == 'ready';
  bool get failed => state == 'failed';

  /// The chain of a power-seq `/state`, or null without a chain object.
  static PowerSeqChain? fromState(Map<String, dynamic>? state) {
    final c = state?['chain'];
    if (c is! Map<String, dynamic>) return null;
    String str(String k) => c[k] is String ? c[k] as String : '';
    final ts = c['ts'];
    return PowerSeqChain(
      state: str('state'),
      step: str('step'),
      fault: str('fault'),
      requester: str('requester'),
      ts: ts is num || ts is String ? ts : null,
    );
  }

  @override
  bool operator ==(Object other) =>
      other is PowerSeqChain &&
      other.state == state &&
      other.step == step &&
      other.fault == fault &&
      other.requester == requester &&
      other.ts == ts;

  @override
  int get hashCode => Object.hash(state, step, fault, requester, ts);
}

/// Put the shack PC to sleep (bwpc agent). No value; publish unretained
/// (cmdRetain['muehle/power/shack-pc']! = false).
String shackPcSleepPayload() => jsonEncode({'action': 'sleep'});

/// power-seq phases in which the station is mid-transition. The sequencer
/// rejects `start` in all of them; the console shows them amber with the
/// current /state.step.
const powerSeqTransitionPhases = {'starting', 'stopping', 'entering_standby', 'waking'};

/// power-seq phases that accept `start` (start from standby = wake).
const powerSeqStartablePhases = {'idle', 'standby'};

/// Deliberate low-power phases: shown amber, never fault-red.
const powerSeqStandbyPhases = {'standby', 'entering_standby', 'waking'};

/// The operator-facing word for a sequencer phase — one vocabulary for the
/// power panel and the station schematic.
String powerSeqLabel(String phase, String fault) => fault.isNotEmpty
    ? 'FAULT'
    : const {
          'running': 'ON',
          'starting': 'STARTING',
          'stopping': 'STOPPING',
          'entering_standby': 'ENTER STANDBY',
          'standby': 'STANDBY',
          'waking': 'WAKING',
        }[phase] ??
        'IDLE';

// --- HF switch / PA arm ------------------------------------------------------

String switchSetPaPayload(String onOff) => cmdPayload('set_pa', onOff);
String switchSetTrxPayload(String onOff) => cmdPayload('set_trx', onOff);

// pa-arm.set_enabled value is a **string** "true" / "false".
// It sets the arm *permit* only (PLC #1 firmware gates still decide the
// relay). Published retained by the PA card's one-tap ARM PERMIT
// button (pa_arm_row.dart), by powerseq and by PLC front-panel button A.
String paArmPayload(bool enabled) =>
    cmdPayload('set_enabled', enabled ? 'true' : 'false');

// --- Rotator -----------------------------------------------------------------

String rotatorAzPayload(double az) =>
    jsonEncode({'action': 'set_az', 'az': az});

/// A maintenance nudge: set_az tagged `override:"maintenance"`. The rotator
/// bridge accepts it only while the antenna mode is maintenance with
/// `lock.nudge`; it refuses an untagged set_az then. Only the console sends
/// it (intent tagging that keeps automation out — never beamsteer).
String rotatorAzOverridePayload(double az) =>
    jsonEncode({'action': 'set_az', 'az': az, 'override': nudgeOverride});

/// Which rotator a map dial reads, per page. The wrc HF rotator speaks
/// `set_az` with a numeric `az`; the VHF sat az-rotator (spid-ercm-rotator-
/// bridge) speaks the station value-key convention — `goto` with a string
/// degree under `value` (R3). Both are one-shot (KTD13), so every aim
/// publish goes out unretained.
class RotatorSurface {
  /// Full state slot address, e.g. `muehle/hf/rotator`.
  final String stateSlot;

  /// Segment passed to [cmdTopic], e.g. `hf/rotator`.
  final String cmdSlot;

  /// /state key of the commanded azimuth: `target_az` (wrc bridge) vs
  /// `target` (sat bridge).
  final String targetKey;

  /// Whether the direction-preset rail (HF big-DX headings) makes sense for
  /// this rotator. The VHF dial aims by tap only.
  final bool showPresets;

  /// The /cmd payload that aims this rotator at [deg].
  final String Function(double deg) aimPayload;

  /// Every cmd slot the map's STOP / E-STOP halts (the VHF array stops
  /// both axes, like the sat panel's STOP), and the payload it sends.
  final List<String> stopSlots;
  final String Function() stopPayload;

  /// The /cmd payload that parks this rotator, or null when it has no park.
  /// Park is a bridge-side mount-level intent: it goes to ONE of
  /// [stopSlots] (the first online) and the bridge moves every axis to its
  /// configured park position (/meta `capabilities.limits.park`).
  final String Function()? parkPayload;

  /// Half the drawn main-lobe width, degrees (visual only).
  final double beamHalfWidthDeg;

  const RotatorSurface(
    this.stateSlot,
    this.cmdSlot, {
    required this.targetKey,
    required this.showPresets,
    required this.aimPayload,
    required this.stopSlots,
    required this.stopPayload,
    this.parkPayload,
    required this.beamHalfWidthDeg,
  });
}

const RotatorSurface hfRotator = RotatorSurface(
  'muehle/hf/rotator',
  'hf/rotator',
  targetKey: 'target_az',
  showPresets: true,
  aimPayload: rotatorAzPayload,
  stopSlots: ['hf/rotator'],
  stopPayload: rotatorStopPayload,
  beamHalfWidthDeg: 30,
);

/// The VHF array azimuth: `muehle/uhf/az-rotator` /state keys `az` / `target`
/// / `moving` (el lives on its own slot and is the SatRotatorPanel's business).
const RotatorSurface vhfRotator = RotatorSurface(
  'muehle/uhf/az-rotator',
  'uhf/az-rotator',
  targetKey: 'target',
  showPresets: false,
  aimPayload: satRotatorGotoPayload,
  stopSlots: ['uhf/az-rotator', 'uhf/el-rotator'],
  stopPayload: satRotatorStopPayload,
  parkPayload: satRotatorParkPayload,
  // X-Quad main lobe, roughly ±20° at the -3 dB points.
  beamHalfWidthDeg: 20,
);

String rotatorStopPayload() => jsonEncode({'action': 'stop'});
String rotatorFwdPayload() => jsonEncode({'action': 'fwd'});
String rotatorRevPayload() => jsonEncode({'action': 'rev'});

// --- Sat rotators (uhf/az-rotator + uhf/el-rotator) ---------------------------
//
// R3: goto takes degrees under `value` — the station /cmd value-key
// convention, NOT the wrc hf/rotator set_az deviation above. The bridge
// parses the string; both are one-shot (KTD13), so callers pass
// cmdRetain[...]! which is false for both slots.

String satRotatorGotoPayload(double deg) => cmdPayload('goto', deg.toString());

String satRotatorStopPayload() => jsonEncode({'action': 'stop'});

/// Park the whole sat mount (both axes) at the bridge's configured park
/// position — one atomic bridge-side intent, so send it to ONE slot only.
String satRotatorParkPayload() => jsonEncode({'action': 'park'});

// --- X-Quad polarization (uhf/pol-ctrl) ---------------------------------------
//
// R14/m5stamp-pol-ctrl contract: set_pol takes the canonical phase under
// `value` — the station /cmd value-key convention. The phase is one shared
// setting for BOTH X-Quads; valid vocabulary is h|v|cl|cr. /cmd is RETAINED
// (cmdRetain['muehle/uhf/pol-ctrl']! = true): desired steady state that
// re-applies on reconnect, in deliberate contrast to the one-shot sat
// rotators above (KTD13).

String setPolPayload(String pol) => cmdPayload('set_pol', pol);

// --- UHF radio (muehle/uhf/radio, icom9700-radio-bridge) ----------------------
//
// Receive-only posture (2026-09): the action set is exactly audio_on,
// audio_off, power_on, monitor_on, monitor_off, park_radio — no value arguments, the
// action name is the whole intent. All are published with
// cmdRetain['muehle/uhf/radio']! = false (one-shot; a stale queued demand
// must never re-fire after a bridge restart). There is no PTT/arm/tuning
// path anymore — remote TX control was removed with the pivot.

String uhfRadioAudioOnPayload() => jsonEncode({'action': 'audio_on'});

String uhfRadioAudioOffPayload() => jsonEncode({'action': 'audio_off'});

String uhfRadioPowerOnPayload() => jsonEncode({'action': 'power_on'});

String uhfRadioMonitorOnPayload() => jsonEncode({'action': 'monitor_on'});

String uhfRadioMonitorOffPayload() => jsonEncode({'action': 'monitor_off'});

/// Retune the radio to the bridge's configured park frequency + mode (via a
/// rigctld on scmino — the bridge owns the target; /meta
/// `capabilities.park` is present only when it is configured).
String uhfRadioParkPayload() => jsonEncode({'action': 'park_radio'});

// --- Ultrabeam controller ----------------------------------------------------

String antCtrlFrequencyPayload(int freqHz) =>
    jsonEncode({'action': 'frequency', 'freq_hz': freqHz});

String antCtrlDirectionPayload(String direction) =>
    cmdPayload('direction', direction);

String antCtrlBandPayload(String band) => cmdPayload('band', band);

String antCtrlRetractPayload() => jsonEncode({'action': 'retract'});

// --- Smart rotation (beamsteer) ------------------------------------------------

String beamSteerEnablePayload(bool enabled) =>
    jsonEncode({'action': enabled ? 'enable' : 'disable'});

/// One-shot aim request: put a lobe on bearing [deg]. Publish unretained —
/// the topic's retained message is the AUTO on/off steady state.
String beamSteerAimPayload(double deg) =>
    jsonEncode({'action': 'aim', 'value': deg.round()});

// --- Antenna mode (hf/ant-mode, antmode) -------------------------------------
//
// All three are one-shot transition requests on a retained topic that
// antmode clears after applying (cmdRetain['muehle/hf/ant-mode']! = true).
// Each carries `ts` (UTC, RFC 3339): antmode drops a request older than 30 s
// (or more than 5 s in the future). Without it a request that reaches the
// broker while antmode is dead would sit retained and apply whenever antmode
// comes back, hours later — a stale `normal` would unlock a storm and
// acknowledge its warnings. The cost: a tablet clock more than 5 s ahead, or
// a request held up longer than 30 s, is dropped (antmode logs a Warn and
// the mode does not change on screen).

/// [now] as antmode's `ts`: UTC, whole seconds, `Z`.
String antModeTs([DateTime? now]) {
  final t = (now ?? DateTime.now()).toUtc();
  return '${t.toIso8601String().split('.').first.replaceAll('Z', '')}Z';
}

/// Enter [mode] (`normal` | `storm` | `maintenance`). Re-sending the current
/// mode is a no-op on the antmode side — it does not re-park.
String antModePayload(String mode, {DateTime? now}) =>
    jsonEncode({'action': 'set_ant_mode', 'value': mode, 'ts': antModeTs(now)});

/// Re-run the park for the current locked mode (new lock seq; storm
/// recomputes the heading from the current wind). Ignored in normal.
String antModeReparkPayload({DateTime? now}) => jsonEncode({'action': 'repark', 'ts': antModeTs(now)});

/// Clear `storm_suggested` for the warnings active now (a new or escalated
/// warning suggests again).
String antModeDismissPayload({DateTime? now}) =>
    jsonEncode({'action': 'dismiss_suggestion', 'ts': antModeTs(now)});

// --- PA ----------------------------------------------------------------------

String paSetModePayload(String mode) => cmdPayload('set_mode', mode);
String paSetBandPayload(String band) => cmdPayload('set_band', band);

// --- Tuner -------------------------------------------------------------------

// tuner.set_inline value is a real JSON bool.
String tunerInlinePayload(bool inline) => cmdPayload('set_inline', inline);

// tuner.tune value is a **string**: "auto" (TGXL; the ATR-era "mem"/"full" are
// still accepted by the bridge as aliases).
String tunerTunePayload(String mode) => cmdPayload('tune', mode);

// --- Antenna select / switch -------------------------------------------------

String antennaSelectPayload(String request) => jsonEncode({'request': request});

String antennaSwitchPayload(String port) => jsonEncode({'select': port});

/// The operator's antenna for [band] (antennaselect `band_choice`): one of the
/// band's option ports. One-shot: publish NOT retained, although the
/// antenna-select topic's retained message is the auto/manual steady state —
/// antennaselect persists the choice itself.
String antennaChoosePayload(String band, String port) => jsonEncode({
      'choose': {'band': band, 'port': port},
    });

// --- Radio DVK + band ---------------------------------------------------------

String dvkPlayPayload(int id) =>
    jsonEncode({'action': 'dvk_play_${id.clamp(1, 12)}'});

String dvkStopPayload([int? id]) =>
    jsonEncode({'action': 'dvk_stop', 'value': id?.toString() ?? ''});

String radioSetBandPayload(String band) => cmdPayload('set_band', band);

// radio.set_mode value is the canonical mode: "cw" / "usb" / "lsb".
String radioSetModePayload(String mode) => cmdPayload('set_mode', mode);

/// The SSB/CW toggle behind re-tapping the active band button: CW goes to
/// SSB with the conventional sideband for the tuned frequency (LSB below
/// 10 MHz, USB above), every other mode (SSB, data, unknown) goes to CW.
String toggledSsbCwMode(String? mode, num? freqHz) {
  if (mode != 'cw') return 'cw';
  return (freqHz != null && freqHz < 10000000) ? 'lsb' : 'usb';
}

String radioSetMicProfilePayload(String name) =>
    cmdPayload('set_mic_profile', name);

// radio.select_rx value is the canonical receive input: "ant1" / "ant2" /
// "rx_a" (flexbridge sends `slice set <idx> rxant=` to the listened-on slice).
String radioSelectRxPayload(String input) => cmdPayload('select_rx', input);

/// The RX-antenna toggle: RX A goes back to ANT 1, every other input (ANT 1,
/// or an unusual ANT 2 / XVTA set from SmartSDR) goes to RX A.
String toggledRxInput(String? current) => current == 'rx_a' ? 'ant1' : 'rx_a';

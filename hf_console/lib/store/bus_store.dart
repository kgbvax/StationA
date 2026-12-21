import 'dart:async';
import 'dart:collection';
import 'dart:convert';
import 'package:clock/clock.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/scheduler.dart';

import 'ant_mode.dart';
import 'auto_op.dart';
import 'auto_rate.dart';
import 'wiring.dart' show expectedSlots, optionalSlots;

/// Whether an HF carrier is up, as far as the bus can tell.
enum RfState { rx, tune, tx }

class Slot {
  final String address;
  Map<String, dynamic>? meta;
  Map<String, dynamic>? state;
  String? status;
  Map<String, dynamic>? cmd;

  /// When /status last changed for this slot (local clock). Best-effort:
  /// on a fresh connect the retained status counts as a change, so the
  /// timestamp floors at connect time, never earlier bus truth. An empty
  /// (retained-clear) status payload is a change too.
  DateTime? statusChangedAt;

  /// When the device link (/state.device_online) last changed. Bridges flip
  /// device_online inside /state while their LWT stays 'online', so this is
  /// the only honest timestamp for 'device unreachable' rows.
  DateTime? deviceChangedAt;

  Slot(this.address);

  bool get bridgeOnline => status == 'online';
  bool get deviceOnline {
    // Physical-device bridges publish /state.device_online explicitly. Logic
    // slots (antenna-select, power-seq, hadiscovery) have no physical device
    // link and therefore omit the key; treat them as online once their state
    // snapshot has arrived.
    if (state == null) return false;
    // Session-bearing slots (muehle/uhf/radio, icom9700-radio-bridge)
    // repurpose device_online as CI-V control-session liveness: a healthy
    // idle session publishes false BY DESIGN (R16), and session_state is the
    // idle-vs-fault discriminator. Reading false as "device unreachable"
    // here would put the healthy radio on the faults bar around the clock,
    // so its presence means bridge-reachable — a dead session surfaces as
    // the slot's error, not as an unreachable-device row.
    if (state!.containsKey('session_state')) return true;
    if (!state!.containsKey('device_online')) return true;
    return state!['device_online'] == true;
  }

  /// On-demand-session slots (state carries `session_state`, e.g.
  /// muehle/uhf/radio from icom9700-radio-bridge): there `device_online` is
  /// CAPTURE-session liveness and `false` is the healthy idle (R16
  /// carve-out), so folding it into liveness here would flag a healthy idle
  /// radio as a station fault. These slots key
  /// [isOnline] and the offline listing on /status (bridge process liveness)
  /// alone; session trouble still surfaces via /state.error → fault history.
  bool get sessionSlot => state?.containsKey('session_state') ?? false;

  bool get isOnline => bridgeOnline && (sessionSlot || deviceOnline);
}

/// A split with VFO A on another band than the TX slice, as flexbridge reports
/// it (`/state.split` + `cross_band`, RX side = slice A, TX side = `/state`
/// proper). The RF chain follows the TX side, so this is an operator-intent
/// warning, not a hardware fault.
class SplitState {
  final String rxBand;
  final int? rxFreqHz;
  final String txBand;
  final int? txFreqHz;

  const SplitState({required this.rxBand, this.rxFreqHz, required this.txBand, this.txFreqHz});

  // Value equality so `context.select` rebuilds the banner only when a side
  // actually changes, not on every store notification.
  @override
  bool operator ==(Object other) =>
      other is SplitState &&
      other.rxBand == rxBand &&
      other.rxFreqHz == rxFreqHz &&
      other.txBand == txBand &&
      other.txFreqHz == txFreqHz;

  @override
  int get hashCode => Object.hash(rxBand, rxFreqHz, txBand, txFreqHz);
}

/// One recorded fault or error seen on the bus.
class FaultRecord {
  final String address;
  final String text;
  String ts;
  bool active;

  FaultRecord({required this.address, required this.text, required this.ts, this.active = true});

  String get key => '$address|$text';
}

/// Freshness of one slot whose `/state` carries a `seq` (the auto-op slot
/// of 75auto, contract §6). A retained `/state` at the subscribe can be
/// old. Only a `/beat`, or a live `/state` with a new `seq`, proves that
/// the publisher runs now.
class _Freshness {
  /// The `seq` of the last `/state` since the connect, retained or live.
  int? seq;

  /// When the last fresh message arrived (local clock). Null before one.
  DateTime? at;
}

class BusStore extends ChangeNotifier {
  /// [coalesceNotify] true: bus messages notify the listeners at most once
  /// per frame instead of once per message (see [_notifyBus]). The app sets
  /// it; tests keep the default, a notification per message.
  /// [scheduleFrameCallback] replaces the scheduler binding in tests.
  BusStore({
    this.coalesceNotify = false,
    @visibleForTesting void Function(VoidCallback flush)? scheduleFrameCallback,
  }) : _scheduleFrameCallback = scheduleFrameCallback ?? _bindingFrameCallback;

  final bool coalesceNotify;
  final void Function(VoidCallback flush) _scheduleFrameCallback;

  /// Longest wait for a coalesced notification when no frame comes: a
  /// hidden browser tab draws no frames, but DvkAutoRepeat and the other
  /// store listeners must still see the bus.
  static const notifyFallback = Duration(milliseconds: 100);

  bool _notifyPending = false;
  Timer? _notifyFallbackTimer;
  bool _disposed = false;

  static void _bindingFrameCallback(VoidCallback flush) {
    SchedulerBinding.instance
      ..scheduleFrameCallback((_) => flush())
      ..scheduleFrame();
  }

  /// Notification for a bus message. The console subscribes `muehle/#`, and
  /// about 20 panels watch the whole store, so a notification per message
  /// rebuilt all of them for every meter /state. With [coalesceNotify] the
  /// messages of one frame cause one notification, at the start of the next
  /// frame (before the build), or after [notifyFallback] when no frame runs.
  void _notifyBus() {
    if (!coalesceNotify) {
      notifyListeners();
      return;
    }
    if (_notifyPending) return;
    _notifyPending = true;
    _scheduleFrameCallback(_flushNotify);
    _notifyFallbackTimer = Timer(notifyFallback, _flushNotify);
  }

  void _flushNotify() {
    if (!_notifyPending || _disposed) return;
    _notifyPending = false;
    _notifyFallbackTimer?.cancel();
    _notifyFallbackTimer = null;
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    _notifyFallbackTimer?.cancel();
    _graceTimer?.cancel();
    super.dispose();
  }

  final Map<String, Slot> _slots = {};
  final _highFreq = <String, ValueNotifier<dynamic>>{};
  final List<FaultRecord> _faultHistory = [];

  /// Payloads rejected by apply's type guards (non-object JSON on meta/state/
  /// cmd, non-string on status). Diagnostic only — the house style has no
  /// logger; surface it like the other store getters. A rejected payload
  /// keeps the previous plane value: it must neither throw out of the MQTT
  /// batch loop (T2) nor clobber or clear last-good state.
  int _malformedPayloads = 0;
  int get malformedPayloads => _malformedPayloads;

  /// When the MQTT link came up this session. Silence reporting (expected
  /// slots never heard from) runs on a grace period after it — NOT after the
  /// first message: a broker with no retained payloads under muehle/# (fresh
  /// or migrated broker, retention wipe) delivers zero messages, yet that is
  /// exactly the dead-station case the report exists for.
  DateTime? _connectedAt;
  static const _silenceGrace = Duration(seconds: 3);

  /// Whether the MQTT link to the broker is up. Panel controls gate on this
  /// (in addition to per-slot isOnline) so stale pre-sleep state can never
  /// render as operable while the link is down.
  bool _linkUp = false;
  bool get linkUp => _linkUp;
  DateTime? _linkDownAt;

  Timer? _graceTimer;

  /// Call from the MQTT service when a (re)connect has been established.
  /// Restarts the silence grace — a reconnect re-floods retained state —
  /// and schedules the one-shot re-check so the silence report appears even
  /// on a band quiet enough that no further bus message ever rebuilds the UI.
  ///
  /// [scheduleGraceNotify] false skips the grace timer — for tests, which
  /// must not leave a pending timer behind at teardown.
  void markConnected({bool scheduleGraceNotify = true}) {
    _connectedAt = clock.now();
    _linkUp = true;
    _graceTimer?.cancel();
    // The broker sends the retained /state again: nothing is fresh until a
    // new message arrives on this connection. A beat is not retained, so the
    // last one belongs to the old connection.
    _freshness.clear();
    _autoOpBeat = null;
    notifyListeners();
    if (scheduleGraceNotify) {
      _graceTimer = Timer(_silenceGrace, notifyListeners);
    }
  }

  /// Call from the MQTT service when the link drops (disconnect, reconnect
  /// in progress, or the app backgrounding). Without it the store has no
  /// notion of the link: retained snapshots keep every control enabled and
  /// the faults list green while commands are silently dropped.
  void markDisconnected() {
    if (!_linkUp) return;
    _linkUp = false;
    _linkDownAt = clock.now();
    _graceTimer?.cancel();
    _graceTimer = null;
    notifyListeners();
  }

  /// The station antenna mode (`muehle/hf/ant-mode`), read per the slot's
  /// rules: no retained state → normal; a locked snapshot holds while the
  /// owner's /status is offline (a dead owner never unlocks); a malformed
  /// snapshot keeps the last known mode (and counts in [malformedPayloads]).
  AntModeState _antMode = AntModeState.normal;
  AntModeState get antMode => _antMode;

  /// The view of 75auto (`muehle/hf/auto-op`), parsed from its /state. A
  /// malformed document keeps the last good view (and counts in
  /// [malformedPayloads]). An empty retained /state clears it.
  AutoOpView? _autoOp;
  AutoOpView? get autoOp => _autoOp;

  /// The logged QSOs and bands of 75auto for the RATE box, collected from
  /// each view (`auto_rate.dart`).
  final AutoRateHistory autoRate = AutoRateHistory();

  /// The parsed /meta of the auto-op slot, or null.
  AutoOpMeta? _autoOpMeta;
  AutoOpMeta? get autoOpMeta => _autoOpMeta;

  /// The last /beat of the auto-op slot on this connection, or null.
  AutoOpBeat? _autoOpBeat;
  AutoOpBeat? get autoOpBeat => _autoOpBeat;

  final Map<String, _Freshness> _freshness = {};

  /// When the last fresh message of [addr] arrived on the local clock: a
  /// /beat, or a live /state with a new `seq`. Null before one arrived on
  /// this connection.
  DateTime? freshAt(String addr) => _freshness[addr]?.at;

  /// Time since the last fresh message of [addr], on the local clock. Null
  /// before one arrived on this connection. It keeps growing while the link
  /// is down.
  Duration? stateAge(String addr) {
    final at = _freshness[addr]?.at;
    return at == null ? null : clock.now().difference(at);
  }

  /// Whether a fresh message of [addr] arrived on this connection. False
  /// while the link is down, and false for a /state that is only the
  /// retained copy of the broker. The caller judges staleness with
  /// [stateAge].
  bool stateFresh(String addr) => _linkUp && _freshness[addr]?.at != null;

  void _markFresh(String addr) {
    (_freshness[addr] ??= _Freshness()).at = clock.now();
  }

  /// A /state with a `seq`. It is fresh when it is live (not the retained
  /// copy that the broker sends at the subscribe) and its `seq` differs
  /// from the last one on this connection. The MQTT retain flag is the
  /// honest sign of the retained copy: a broker sets it only for the
  /// delivery at the subscribe (MQTT 3.1.1, 3.3.1.3).
  void _stateSeq(String addr, int? seq, bool retained) {
    if (seq == null) return;
    final f = _freshness[addr] ??= _Freshness();
    if (!retained && seq != f.seq) f.at = clock.now();
    f.seq = seq;
  }

  /// A /beat of [addr]. Not retained, so it never creates a slot: a slot
  /// without /status would read as bridge down.
  void _applyBeat(String addr, dynamic payload) {
    final value = _decodePayload(payload);
    if (value is! Map<String, dynamic>) {
      _malformedPayloads++;
      _notifyBus();
      return;
    }
    if (addr == autoOpSlot) {
      final beat = _autoOpBeat = AutoOpBeat.fromBeat(value);
      // A /beat names the seq of the latest /state. Another seq than the
      // one of the view here: a /state did not arrive, and the view is
      // behind until the next change of 75auto (often a whole period). A
      // lower seq counts too: 75auto starts again at 1 after a restart.
      final have = _freshness[addr]?.seq;
      final want = beat.stateSeq;
      if (want != null && have != null && want != have) onStateLost?.call(addr);
    }
    _markFresh(addr);
    _notifyBus();
  }

  /// Called with the slot address when a /beat shows a lost /state. The MQTT
  /// service then fetches the retained /state again.
  void Function(String addr)? onStateLost;

  UnmodifiableMapView<String, Slot> get slots => UnmodifiableMapView(_slots);
  UnmodifiableListView<FaultRecord> get faultHistory => UnmodifiableListView(_faultHistory);

  ValueNotifier<T> hot<T>(String path, T initial) {
    return (_highFreq[path] ??= ValueNotifier<T>(initial)) as ValueNotifier<T>;
  }

  /// Topic of the currently-working-station document (retained, published by
  /// working-station (opsotter) as a sibling of its slot planes). It is a side
  /// value, not a slot: it has no /status of its own (liveness = the
  /// muehle/hf/station-log slot's /status AND the document's `device_online`),
  /// so it never enters [slots] or [offlineList].
  static const workingTopic = 'muehle/hf/station-log/working';

  Map<String, dynamic>? _workingState;

  /// The last valid working-station document `{ts, device_online, selected?}`,
  /// or null when none was received (or it was cleared).
  Map<String, dynamic>? get workingState => _workingState;

  /// The operator-keyed station (`selected` object) of [workingState].
  dynamic get workingSelected => _workingState?['selected'];

  void _applyWorking(dynamic payload) {
    if (payload == null || (payload is String && payload.isEmpty)) {
      _workingState = null;
    } else {
      final value = _decodePayload(payload);
      if (value is Map<String, dynamic>) {
        _workingState = value;
      } else {
        _malformedPayloads++;
      }
    }
    _notifyBus();
  }

  /// Every topic shape [apply] consumes, as MQTT read patterns. The narrow
  /// `console` broker account must allow each of them
  /// (`../mqtt-broker/acl.conf.example`, checked by
  /// test/store/console_acl_test.dart): the broker drops a message the ACL
  /// does not allow without an error. `/cmd` is kept by [apply] but shown by
  /// no panel, so it is not listed. Update this list when [apply] starts to
  /// read a new topic.
  static const consoleReadTopics = [
    'muehle/+/+/state',
    'muehle/+/+/meta',
    'muehle/+/+/status',
    'muehle/hf/auto-op/beat', // [_applyBeat]: only 75auto sends a /beat
    workingTopic, // [_applyWorking]
  ];

  void apply(String topic, dynamic payload, bool retained) {
    if (topic == workingTopic) {
      _applyWorking(payload);
      return;
    }
    final parts = topic.split('/');
    if (parts.isEmpty) return;
    final plane = parts.removeLast();
    final addr = parts.join('/');
    if (plane == 'beat') {
      _applyBeat(addr, payload);
      return;
    }
    if (!const {'meta', 'state', 'status', 'cmd'}.contains(plane)) {
      return;
    }

    final slot = _slots.putIfAbsent(addr, () => Slot(addr));

    if (payload == null || (payload is String && payload.isEmpty)) {
      // cleared semantics: empty retained payload clears the plane
      switch (plane) {
        case 'meta':
          slot.meta = null;
          if (addr == autoOpSlot) _autoOpMeta = null;
        case 'state':
          if (slot.state != null) slot.deviceChangedAt = clock.now();
          slot.state = null;
          if (addr == antModeSlot) _antMode = AntModeState.normal;
          if (addr == autoOpSlot) _autoOp = null;
        case 'status':
          if (slot.status != null) slot.statusChangedAt = clock.now();
          slot.status = null;
        case 'cmd':
          slot.cmd = null;
      }
    } else {
      final value = _decodePayload(payload);
      // Type guards, not casts (T2): a non-object payload ([1,2], 42, true,
      // or non-JSON text that _decodePayload passed through raw) used to
      // throw a TypeError out of the MQTT ingestion batch — every message
      // after it in that batch was dropped, and a poisoned retained payload
      // re-aborted the same replay on every reconnect. A rejected payload
      // keeps the previous plane value.
      switch (plane) {
        case 'meta':
          if (value is Map<String, dynamic>) {
            slot.meta = value;
            if (addr == autoOpSlot) _autoOpMeta = AutoOpMeta.fromMeta(value);
          } else {
            _malformedPayloads++;
          }
        case 'state':
          if (value is Map<String, dynamic>) {
            final oldState = slot.state;
            slot.state = value;
            // device_online carries the operator-visible liveness; stamp its
            // flips so 'device unreachable' rows can show when it happened.
            if (oldState == null || oldState['device_online'] != slot.state!['device_online']) {
              slot.deviceChangedAt = clock.now();
            }
            _updateHotValues(addr, slot.state!);
            _updateFaultHistory(addr, slot.state);
            if (addr == antModeSlot) {
              final parsed = AntModeState.parse(value);
              if (parsed != null) {
                _antMode = parsed;
              } else {
                _malformedPayloads++;
              }
            }
            if (addr == autoOpSlot) {
              final parsed = AutoOpView.fromState(value);
              if (parsed != null) {
                _autoOp = parsed;
                autoRate.add(parsed);
                _stateSeq(addr, parsed.seq, retained);
              } else {
                // A malformed document proves no fresh view: the page keeps
                // showing the last good one with its age.
                _malformedPayloads++;
              }
            } else {
              _stateSeq(addr, value['seq'] is int ? value['seq'] as int : null, retained);
            }
          } else {
            _malformedPayloads++;
          }
        case 'status':
          if (value is String) {
            if (slot.status != value) slot.statusChangedAt = clock.now();
            slot.status = value;
          } else {
            _malformedPayloads++;
          }
        case 'cmd':
          if (value is Map<String, dynamic>) {
            slot.cmd = value;
          } else {
            _malformedPayloads++;
          }
      }
    }
    _notifyBus();
  }

  /// Accept either a decoded object or a JSON string. The real broker path
  /// decodes before calling apply, but tests and direct callers may pass JSON.
  dynamic _decodePayload(dynamic payload) {
    if (payload is String) {
      try {
        return jsonDecode(payload);
      } catch (_) {
        return payload;
      }
    }
    return payload;
  }

  void _updateFaultHistory(String addr, Map<String, dynamic>? state) {
    if (optionalSlots.contains(addr)) return;
    final fault = _stringFrom(state?['fault']);
    final error = _stringFrom(state?['error']);
    final ts = _stringFrom(state?['ts']) ?? DateTime.now().toIso8601String();
    final activeText = _activeFaultText(fault, error);

    // Mark any previously active record for this address as cleared if it no
    // longer matches the current active fault text.
    for (final r in _faultHistory) {
      if (r.address == addr && r.active && r.text != activeText) {
        r.active = false;
      }
    }

    if (activeText.isEmpty) return;

    final key = '$addr|$activeText';
    final existing = _faultHistory.where((r) => r.key == key).lastOrNull;
    if (existing != null) {
      existing.active = true;
      // Refresh the timestamp so a repeated fault stays at the top of the
      // sorted list and signals the problem is still present.
      existing.ts = ts;
      return;
    }

    _faultHistory.add(FaultRecord(address: addr, text: activeText, ts: ts));
    if (_faultHistory.length > 30) {
      _faultHistory.removeAt(0);
    }
  }

  String? _stringFrom(dynamic v) {
    if (v == null) return null;
    if (v is String) return v.trim();
    if (v is num || v is bool) return v.toString();
    return v.toString().trim();
  }

  String _activeFaultText(String? fault, String? error) {
    final hasFault = fault != null && fault.isNotEmpty && fault != 'none';
    final hasError = error != null && error.isNotEmpty && error.toUpperCase() != 'NONE';
    if (hasError) {
      return error.toUpperCase();
    }
    if (hasFault) {
      return fault.toUpperCase();
    }
    return '';
  }

  void _updateHotValues(String addr, Map<String, dynamic> state) {
    final prefix = '$addr.';
    state.forEach((k, v) {
      final path = '$prefix$k';
      if (_highFreq.containsKey(path)) {
        _highFreq[path]!.value = v;
      }
    });
  }

  bool get _silenceReportActive {
    final connected = _connectedAt;
    return connected != null && clock.now().difference(connected) > _silenceGrace;
  }

  List<String> get offlineList {
    final out = <String>[];
    // Link state outranks slot state: with the broker link down, retained
    // snapshots are stale by definition and every control is undeliverable.
    if (!_linkUp) {
      out.add('mqtt: link down — all data stale, commands not delivered');
    }
    for (final s in _slots.values) {
      if (s.status != 'online') {
        out.add('${s.address}: bridge down');
      } else if (!s.sessionSlot && !s.deviceOnline && !optionalSlots.contains(s.address)) {
        // sessionSlot devices are exempt: device_online:false is their
        // healthy idle (see [Slot.sessionSlot]); optional slots likewise
        // (see [optionalSlots]).
        out.add('${s.address}: device unreachable');
      }
    }
    // Expected slots this session has heard nothing from at all — the service
    // is down, or was never deployed since the console started. Reported only
    // after the grace period so connect-time silence doesn't trip it.
    if (_silenceReportActive) {
      for (final addr in expectedSlots) {
        if (!_slots.containsKey(addr)) {
          out.add('$addr: silent (no state since connect)');
        }
      }
    }
    return out;
  }

  /// Per-address best-effort "when this went wrong" times, aligned with
  /// [offlineList] (same keys and rows). Silent entries have no Slot — they
  /// map to the session connect time, since "silent since connect" is
  /// precisely their claim. UI must not fall back to render time.
  Map<String, DateTime?> get offlineSince {
    final since = <String, DateTime?>{};
    if (!_linkUp) since['mqtt'] = _linkDownAt;
    for (final s in _slots.values) {
      if (s.status != 'online') {
        since[s.address] = s.statusChangedAt;
      } else if (!s.sessionSlot && !s.deviceOnline && !optionalSlots.contains(s.address)) {
        since[s.address] = s.deviceChangedAt ?? s.statusChangedAt;
      }
    }
    if (_silenceReportActive) {
      final connected = _connectedAt;
      for (final addr in expectedSlots) {
        if (!_slots.containsKey(addr)) {
          since[addr] = connected;
        }
      }
    }
    return since;
  }

  dynamic stateValue(String address, String key) =>
      _slots[address]?.state?[key];

  T? stateValueAs<T>(String address, String key) {
    final v = stateValue(address, key);
    if (v is T) return v;
    return null;
  }

  /// RF reported on any of three independent paths: the radio's tx bit, its
  /// tune carrier, and the PA's own keyed telemetry (the same paths the
  /// cold-switch guard reads, R4.3). [RfState.tune] only when the tune
  /// carrier is the sole path; any tx report wins. Reads last-known state —
  /// a stale TX is still shown, the LINK DOWN banner says it may be stale.
  RfState get rfState {
    final radioTx = stateValueAs<String>('muehle/hf/radio', 'tx') == 'tx';
    final paKeyed = stateValueAs<String>('muehle/hf/pa', 'keyed') == 'tx';
    if (radioTx || paKeyed) return RfState.tx;
    if (stateValueAs<bool>('muehle/hf/radio', 'tuning') == true) return RfState.tune;
    return RfState.rx;
  }

  /// The cross-band split flexbridge reports, or null. Non-null only while
  /// the radio is live (bridge + device online, link up) and
  /// `/state.cross_band` is true: a stale retained snapshot never raises the
  /// warning — LINK DOWN already says everything may be stale.
  SplitState? get splitCrossBand {
    const slot = 'muehle/hf/radio';
    if (!_linkUp) return null;
    if (!(_slots[slot]?.isOnline ?? false)) return null;
    if (stateValueAs<bool>(slot, 'cross_band') != true) return null;
    return SplitState(
      rxBand: stateValueAs<String>(slot, 'rx_band') ?? '',
      rxFreqHz: stateValueAs<num>(slot, 'rx_freq_hz')?.toInt(),
      txBand: stateValueAs<String>(slot, 'band') ?? '',
      txFreqHz: stateValueAs<num>(slot, 'freq_hz')?.toInt(),
    );
  }
}

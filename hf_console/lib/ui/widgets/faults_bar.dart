import 'package:flutter/material.dart';
import 'package:provider/provider.dart';
import '../../store/ant_mode.dart';
import '../../store/auto_op.dart' show autoOpSlot;
import '../../store/bus_store.dart';
import '../../store/station_schematic.dart' show antPoweredSlots;
import '../theme.dart';

class FaultsBar extends StatelessWidget {
  /// Show every row and fill the given height (Station page — the station
  /// health view) instead of the last three rows in a fixed strip.
  final bool expanded;

  const FaultsBar({super.key, this.expanded = false});

  @override
  Widget build(BuildContext context) {
    final store = context.watch<BusStore>();
    final now = DateTime.now();
    final time = '${_twoDigits(now.hour)}:${_twoDigits(now.minute)}:${_twoDigits(now.second)}';

    // Antenna side deliberately unpowered: the sequencer is in standby, or
    // the antennas plug is confirmed off (bridge online + power 'off' — a
    // missing key or a dead plug bridge is unknown, not off, same rule as
    // the PSU line below). The rotators and the Ultrabeam controller then
    // drop off the bus by design; their rows are consequences, not faults.
    final seqPhase = store.stateValueAs<String>('muehle/hf/power-seq', 'phase');
    final antPower = store.stateValueAs<String>('muehle/power/antennas', 'power');
    final antOnline = store.slots['muehle/power/antennas']?.isOnline ?? false;
    final antUnpowered = seqPhase == 'standby' || (antOnline && antPower == 'off');

    final List<_Fault> history = [];
    for (final record in store.faultHistory) {
      // An unpowered antenna device's error (link lost, no reply) is moot:
      // keep it in the list, but greyed, not as an active fault.
      final moot = antUnpowered && antPoweredSlots.contains(record.address);
      history.add(_Fault(
        _ts(record.ts, time),
        _parseTime(record.ts, now),
        '${record.address}: ${record.text}',
        active: record.active && !moot,
      ));
    }

    // If an address has an active fault, the fault text is more useful than the
    // generic offline line, so suppress the offline line for that address.
    final activeFaultAddresses = store.faultHistory
        .where((r) => r.active)
        .map((r) => r.address)
        .toSet();

    final pcAsleep = store.slots['muehle/power/shack-pc']?.status == 'offline';

    final offlineSince = store.offlineSince;
    final List<_Fault> offline = [];
    var antRowsSuppressed = false;
    for (final entry in store.offlineList) {
      final address = entry.split(':').first;
      // The shack PC's agent LWT goes offline whenever the PC sleeps — a
      // normal state the power panel shows as ASLEEP. Its /state.error still
      // reaches the list through the fault history.
      if (address == 'muehle/power/shack-pc') continue;
      // 75auto runs on the shack PC. While the PC is asleep, its LWT is
      // offline as well. Only a confirmed sleep (the agent's /status
      // offline) hides the row. An unknown PC state does not.
      if (address == autoOpSlot && pcAsleep) continue;
      if (antUnpowered && antPoweredSlots.contains(address)) {
        antRowsSuppressed = true;
        continue;
      }
      if (activeFaultAddresses.contains(address)) continue;
      // Stamp the row with when the slot actually went offline — the store
      // tracks /status flips, /state device-link flips and connect time for
      // silent slots individually (retained state lies about recency; a
      // render-time fallback would lie harder and tick on every rebuild).
      final since = offlineSince[address] ?? now;
      offline.add(_Fault(_clockTime(since, time), since, entry, active: true));
    }

    // Root cause: a switched-off PSU silently kills hf/switch,
    // ant-switch and everything downstream of 13.8 V — the wall of
    // 'device unreachable' entries needs its cause named on the top line.
    // Confirmed-off only: a missing 'power' key is unknown, not off —
    // inferring a fault from an absent key manufactures the one claim the
    // inference exists to avoid.
    final psuPower = store.stateValueAs<String>('muehle/power/psu-13v8', 'power');
    final psuOnline = store.slots['muehle/power/psu-13v8']?.isOnline ?? false;
    // Unpowered antenna-side slots are not 13.8 V casualties — don't let them
    // alone name the PSU.
    final hfChainDead = store.offlineList.any((e) =>
        e.startsWith('muehle/hf/') &&
        !(antUnpowered && antPoweredSlots.contains(e.split(':').first)));
    if (psuOnline && psuPower == 'off' && hfChainDead) {
      offline.add(_Fault(time, now, 'muehle/power/psu-13v8: PSU OFF — HF control chain unpowered', active: true));
    }

    // One info line in place of the suppressed rotator/Ultrabeam rows, so
    // their absence from the list is explained rather than silent.
    if (antRowsSuppressed) {
      final why = seqPhase == 'standby' ? 'STANDBY' : 'ANT PWR OFF';
      offline.add(_Fault(time, now, 'muehle/power/antennas: $why — rotators/Ultrabeam unpowered'));
    }

    final faults = _grouped([...history, ...offline]);
    // Active problems first, then by time (newest first).
    faults.sort((a, b) {
      final priA = a.active ? 0 : 1;
      final priB = b.active ? 0 : 1;
      final pri = priA.compareTo(priB);
      if (pri != 0) return pri;
      return b.at.compareTo(a.at);
    });
    final visible = expanded ? faults : faults.take(3).toList();
    final activeCount = faults.where((f) => f.active).length;

    return Container(
      color: AppTheme.card,
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: expanded ? MainAxisSize.max : MainAxisSize.min,
        children: [
          Row(
            mainAxisAlignment: MainAxisAlignment.spaceBetween,
            children: [
              Text('FAULTS', style: AppTheme.mono(12, weight: FontWeight.w700, letterSpacing: 0.14, color: AppTheme.txtMute)),
              // Whether anything is wrong, not how many: the rows say what.
              // All clear needs no tag — the empty-list row says so.
              if (activeCount > 0) _Tag('ACTIVE', AppTheme.red),
            ],
          ),
          const SizedBox(height: 6),
          // Antenna mode: the lock and the storm suggestion are station
          // state, not faults — amber banners above the list, not rows in it
          // (a failed park still lands in the list via the slot's /state.fault).
          ..._antModeBanners(store.antMode),
          if (visible.isEmpty)
            // No timestamp: "now" is not when anything happened.
            _FaultRow(fault: _Fault('', now, 'No faults', active: false))
          else if (expanded)
            Expanded(
              child: ListView(
                padding: EdgeInsets.zero,
                children: [for (final f in visible) _FaultRow(fault: f)],
              ),
            )
          else
            ...visible.map((f) => _FaultRow(fault: f)),
        ],
      ),
    );
  }

  /// Faults with the same text and state under one group (the part of the
  /// address before the first "/") become one row: "uhf: el-rotator,
  /// az-rotator, pol-ctrl: bridge down". The row keeps the newest time.
  static List<_Fault> _grouped(List<_Fault> all) {
    final byKey = <String, List<_Fault>>{};
    final order = <String>[];
    for (final f in all) {
      final i = f.text.indexOf(': ');
      final addr = i < 0 ? f.text : f.text.substring(0, i);
      final msg = i < 0 ? '' : f.text.substring(i + 2);
      final slash = addr.replaceFirst('muehle/', '').indexOf('/');
      final key = i < 0 || slash < 0 ? f.text : '${f.active}|${addr.replaceFirst('muehle/', '').substring(0, slash)}|$msg';
      (byKey[key] ??= []).add(f);
      if (byKey[key]!.length == 1) order.add(key);
    }
    final out = <_Fault>[];
    for (final key in order) {
      final list = byKey[key]!;
      if (list.length == 1) {
        out.add(list.first);
        continue;
      }
      final first = list.first;
      final i = first.text.indexOf(': ');
      final group = first.text.substring(0, i).replaceFirst('muehle/', '').split('/').first;
      final msg = first.text.substring(i + 2);
      final names = [for (final f in list) f.text.substring(0, f.text.indexOf(': ')).replaceFirst('muehle/', '').split('/').skip(1).join('/')];
      final newest = list.reduce((a, b) => a.at.isAfter(b.at) ? a : b);
      out.add(_Fault(newest.ts, newest.at, '$group: ${names.join(', ')}: $msg', active: first.active));
    }
    return out;
  }

  static List<Widget> _antModeBanners(AntModeState m) {
    final out = <Widget>[];
    if (m.locked) {
      final detail = [
        if (m.source.isNotEmpty) m.source,
        if (m.phase.isNotEmpty) m.phase,
        if (m.reason.isNotEmpty) m.reason,
      ].join(' · ');
      out.add(_Banner(
        key: const ValueKey('faults-lock-banner'),
        title: '${m.lockReason} · ANTENNA MOTION REFUSED',
        detail: detail,
      ));
    }
    if (m.stormSuggested && !m.locked) {
      final why = m.reason.isNotEmpty
          ? m.reason
          : m.warnings.isNotEmpty
              ? 'DWD ${m.warnings.first.event} active'
              : '';
      out.add(_Banner(
        key: const ValueKey('faults-storm-suggestion'),
        title: 'STORM MODE SUGGESTED',
        detail: why,
      ));
    }
    return out;
  }

  String _twoDigits(int n) => n.toString().padLeft(2, '0');

  String _clockTime(DateTime at, String fallback) {
    if (at.year > 2000) {
      return '${_twoDigits(at.hour)}:${_twoDigits(at.minute)}:${_twoDigits(at.second)}';
    }
    return fallback;
  }

  String _ts(String? ts, String fallback) {
    if (ts != null && ts.length >= 19) {
      return ts.substring(11, 19);
    }
    return fallback;
  }

  DateTime _parseTime(String? ts, DateTime fallback) {
    if (ts == null || ts.isEmpty) return fallback;
    final parsed = DateTime.tryParse(ts);
    return parsed ?? fallback;
  }
}

class _FaultRow extends StatelessWidget {
  final _Fault fault;

  const _FaultRow({required this.fault});

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.only(bottom: 3),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (fault.ts.isNotEmpty) ...[
            Text(
              fault.ts,
              style: AppTheme.mono(13, color: AppTheme.txtFaint, weight: FontWeight.w500),
            ),
            const SizedBox(width: 10),
          ],
          Expanded(
            child: Text(
              // Every slot lives under muehle/; the prefix says nothing.
              fault.text.startsWith('muehle/') ? fault.text.substring(7) : fault.text,
              style: AppTheme.mono(14,
                  color: fault.active ? AppTheme.red : AppTheme.txtMute,
                  weight: fault.active ? FontWeight.w700 : FontWeight.w500),
            ),
          ),
        ],
      ),
    );
  }
}

/// An amber station-state strip at the top of the fault list. Square: it is
/// part of the card, not a control.
class _Banner extends StatelessWidget {
  final String title;
  final String detail;

  const _Banner({super.key, required this.title, required this.detail});

  @override
  Widget build(BuildContext context) {
    return Container(
      margin: const EdgeInsets.only(bottom: 6),
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 5),
      decoration: BoxDecoration(
        color: AppTheme.blend(AppTheme.amber, 0.12),
        border: Border.all(color: AppTheme.amber),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(title, style: AppTheme.mono(13, color: AppTheme.amber, weight: FontWeight.w700)),
          if (detail.isNotEmpty)
            Text(detail, maxLines: 2, overflow: TextOverflow.ellipsis, style: AppTheme.mono(12, color: AppTheme.txt)),
        ],
      ),
    );
  }
}

class _Tag extends StatelessWidget {
  final String label;
  final Color color;

  const _Tag(this.label, this.color);

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
      decoration: BoxDecoration(
        color: AppTheme.blend(color, 0.12),
        border: Border.all(color: color),
        borderRadius: BorderRadius.circular(4),
      ),
      child: Text(label, style: AppTheme.mono(11, color: color, weight: FontWeight.w700)),
    );
  }
}

class _Fault {
  final String ts;
  final DateTime at;
  final String text;
  final bool active;

  const _Fault(this.ts, this.at, this.text, {this.active = false});
}

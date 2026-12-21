/// The band selector of the 75AUTO page. Display only in this work: each
/// band of the band table, with its value from the band survey of 75auto
/// (the points of the band, as the Value column of the 75auto window). A band
/// without a value shows a dash, and the whole pill is dimmed; a tap still
/// requests it. The survey covers every band of the
/// table, so a band that WSJT-X never tuned to in this session is not dimmed.
/// A band whose value is more than 10 % above the value of the current band
/// shows with a thin green border and a green value: a better band. The
/// border keeps the normal width, so it does not compete with the current
/// band.
/// Under the value, the beam sector of the needed stations of the band
/// (`bands[].beam` of 75auto, for example "WSW"), when the survey has one.
/// The column always lists the HF bands from 160 m to 10 m. A band that is
/// not in the band table of 75auto shows dimmed with no dial: 75auto does
/// not change to it.
///
/// A tap on the current band aims the HF rotator at its beam sector: the
/// middle of the sector (WSW = 247.5°), through the same path as a tap on
/// the compass (`publishAim`: beamsteer while its AUTO is live, else the
/// rotator). It needs no 75auto key, only the link. Under a storm or
/// maintenance lock nothing is sent. A short message says what happened.
/// Without a beam sector the current band does nothing.
///
/// A tap on another band of the table sends a signed `band` request to 75auto.
/// The rules change band when no QSO runs, so the tap is a request, not a
/// QSY: the requested band shows with an amber border until the radio is
/// on it. The tap needs the same gate as the other commands of the page.
library;

import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../mqtt/mqtt_service.dart';
import '../../store/aim.dart';
import '../../store/auto_op.dart';
import '../../store/bus_store.dart';
import '../../store/wiring.dart';
import '../theme.dart';
import 'auto_card.dart';
import 'auto_commands.dart';
import 'auto_live.dart';
import 'auto_tips.dart';

class BandSelector extends StatelessWidget {
  /// A horizontal strip for a portrait phone instead of a column.
  final bool horizontal;

  const BandSelector({super.key, this.horizontal = false});

  @override
  Widget build(BuildContext context) {
    final cmd = context.watch<AutoCommander>();
    return AutoTicker(builder: (context, live) => _build(context, cmd, live));
  }

  Widget _build(BuildContext context, AutoCommander cmd, AutoLive live) {
    final store = context.read<BusStore>();
    final view = store.autoOp;
    final entries = _entries(view, store.autoOpMeta?.bands);
    final current = view?.station?.band;
    final pending = view?.station?.bandChange?.target;
    final on = autoGateOf(store, live, keyStored: cmd.keyStored).operate == null;
    // The open request of this page: sent, not refused, and the radio not
    // yet on the band.
    final last = cmd.operate;
    final requested = last != null &&
            last.control == AutoControl.band &&
            last.sent != false &&
            !last.refused &&
            last.value != current
        ? last.value
        : null;
    final currentValue = entries.where((x) => x.$1.band == current).firstOrNull?.$1.value;
    // Aim only with the link up and the HF rotator bridge online, like the
    // compass: a non-retained set_az to a dead bridge is lost.
    final hfRotatorUp = store.linkUp && (store.slots[hfRotator.stateSlot]?.isOnline ?? false);
    final rows = [
      for (final (e, inTable) in entries)
        _BandRow(
          entry: e,
          inTable: inTable,
          current: e.band == current,
          pending: e.band != current &&
              ((pending != null && pending.isNotEmpty && e.band == pending) || e.band == requested),
          better: inTable && e.band != current && isBetterBand(e.value, currentValue),
          horizontal: horizontal,
          onTap: e.band == current
              ? (beamAzimuth(e.beam) != null && hfRotatorUp ? () => _aim(context, e.beam!) : null)
              : (on && inTable ? () => cmd.send(AutoControl.band, e.band) : null),
        ),
    ];
    if (horizontal) {
      // More than 6 pills go in two lines, so each pill on a phone is wide
      // enough for the band name, the value, and the beam sector.
      final perLine = rows.length > 6 ? (rows.length / 2).ceil() : rows.length;
      final lines = [
        for (var i = 0; i < rows.length; i += perLine) rows.sublist(i, (i + perLine).clamp(0, rows.length)),
      ];
      return AutoCard(
        title: 'Band',
        shrink: true,
        child: Column(mainAxisSize: MainAxisSize.min, children: [
          for (final line in lines)
            SizedBox(
              height: 40,
              child: Row(children: [
                for (var i = 0; i < perLine; i++)
                  Expanded(
                    child: i < line.length ? Padding(padding: const EdgeInsets.all(2), child: line[i]) : const SizedBox.shrink(),
                  ),
              ]),
            ),
        ]),
      );
    }
    return AutoCard(
      title: 'Band',
      child: Padding(
        padding: const EdgeInsets.all(3),
        child: LayoutBuilder(builder: (context, c) {
          // Share the height, up to 44 dp a band on a tall screen.
          final h = rows.isEmpty ? 0.0 : (c.maxHeight / rows.length).clamp(0.0, 44.0);
          return Column(children: [
            for (final r in rows)
              SizedBox(height: h, child: Padding(padding: const EdgeInsets.symmetric(vertical: 1.5), child: r)),
          ]);
        }),
      ),
    );
  }

  /// Aims the HF rotator at the middle of the sector [beam] and says so.
  static void _aim(BuildContext context, String beam) {
    final store = context.read<BusStore>();
    final deg = beamAzimuth(beam)!;
    final sent = publishAim(context.read<MqttService>(), store, hfRotator, deg);
    final text = sent
        ? 'Rotator to $beam · ${deg.round()}°'
        : aimRoute(store, hfRotator) != AimRoute.normal
            ? 'Rotator not moved: ${store.antMode.lockReason}'
            : 'Rotator not moved: no MQTT link';
    ScaffoldMessenger.maybeOf(context)
      ?..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(
        content: Text(text, key: const ValueKey('auto-band-aim-message')),
        duration: const Duration(seconds: 3),
      ));
  }

  /// The 16 compass sectors from N, each 22.5° wide.
  static const _sectors = ['N', 'NNE', 'NE', 'ENE', 'E', 'ESE', 'SE', 'SSE', 'S', 'SSW', 'SW', 'WSW', 'W', 'WNW', 'NW', 'NNW'];

  /// The middle of the compass sector [beam] in degrees true, or null for
  /// no sector or an unknown name.
  static double? beamAzimuth(String? beam) {
    final i = _sectors.indexOf((beam ?? '').trim().toUpperCase());
    return i < 0 ? null : i * 22.5;
  }

  /// Whether a band with [value] is better than the current band with
  /// [currentValue]: more than 10 % higher. False without either value.
  static bool isBetterBand(int? value, int? currentValue) =>
      value != null && currentValue != null && value * 10 > currentValue * 11;

  /// The HF bands that the column always lists, with their FT8 dial.
  static const fixedBands = {
    '160m': 1840000,
    '80m': 3573000,
    '40m': 7074000,
    '30m': 10136000,
    '20m': 14074000,
    '17m': 18100000,
    '15m': 21074000,
    '12m': 24915000,
    '10m': 28074000,
  };

  /// The order of the bands, longest wavelength first. A band that is not
  /// in the list goes by its number in metres (cm last), after the list.
  static const _order = ['2200m', '630m', '160m', '80m', '60m', '40m', '30m', '20m', '17m', '15m', '12m', '10m', '6m', '4m', '2m'];

  static double _rank(String band) {
    final i = _order.indexOf(band);
    if (i >= 0) return i.toDouble();
    final m = RegExp(r'^(\d+(?:\.\d+)?)(c?m)$').firstMatch(band);
    if (m == null) return 1e9;
    final metres = double.parse(m.group(1)!) / (m.group(2) == 'cm' ? 100 : 1);
    // Longer wavelength first: a larger number gives a smaller rank.
    return _order.length + 1000 - metres;
  }

  /// The bands of the view and the fixed HF bands in band order, each
  /// with whether it is in the band table of 75auto. Without a view, the
  /// table is the bands of /meta, with no count. Without either, no rows.
  static List<(AutoOpBandCount, bool)> _entries(AutoOpView? view, List<String>? metaBands) {
    final bands = view?.bands;
    final List<AutoOpBandCount> table;
    if (bands != null && bands.isNotEmpty) {
      table = bands.where((b) => b.band != null).toList();
    } else {
      table = [for (final b in metaBands ?? const <String>[]) AutoOpBandCount(band: b, dialHz: fixedBands[b])];
    }
    if (table.isEmpty) return const [];
    final known = {for (final b in table) b.band!};
    final out = <(AutoOpBandCount, bool)>[
      for (final b in table) (b, true),
      for (final e in fixedBands.entries)
        if (!known.contains(e.key)) (AutoOpBandCount(band: e.key, dialHz: e.value), false),
    ];
    // A fixed order by band, never by the dial in the view: a dial can be
    // missing or move inside its band, and the pills must not move.
    out.sort((a, b) => _rank(a.$1.band!).compareTo(_rank(b.$1.band!)));
    return out;
  }
}

class _BandRow extends StatelessWidget {
  final AutoOpBandCount entry;

  /// The band is in the band table of 75auto.
  final bool inTable;

  /// Sends the band request. Null: the pill does nothing.
  final VoidCallback? onTap;
  final bool current;
  final bool pending;

  /// The value of the band is more than 10 % above the current band.
  final bool better;
  final bool horizontal;

  const _BandRow({
    required this.entry,
    required this.inTable,
    required this.current,
    required this.pending,
    required this.better,
    required this.horizontal,
    this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final band = entry.band!;
    final label = band.endsWith('m') && !band.endsWith('cm') ? band.substring(0, band.length - 1) : band;
    // A band outside the band table is off, and so is a band of the table
    // without a value (a dash), which still stays tappable. `seen` (a decode
    // batch in this session) says nothing about the survey value.
    final off = !inTable || (entry.value == null && !current && !pending);
    final border = current
        ? AppTheme.accent
        : (pending ? AppTheme.amber : (better ? AppTheme.green : (off ? AppTheme.cardLine : AppTheme.cardLineHi)));
    final text = current ? AppTheme.accent : (pending ? AppTheme.amber : (off ? AppTheme.txtFaint : AppTheme.txt));
    final tip = current
        ? (entry.beam == null
            ? '$band: the band of the radio now.'
            : '$band: the band of the radio now. Tap to turn the rotator to ${entry.beam}.')
        : inTable
            ? (better
                ? '$band: value more than 10 % above the current band. ${AutoControl.band.tip}'
                : '$band: ${AutoControl.band.tip}')
            : '$band: not in the band table of 75auto. 75auto does not change to it.';
    return autoTip(tip, GestureDetector(
      behavior: HitTestBehavior.opaque,
      onTap: onTap,
      child: Container(
      key: ValueKey('auto-band-$band'),
      decoration: BoxDecoration(
        color: current ? AppTheme.accentDim : AppTheme.pane,
        border: Border.all(color: border, width: current || pending ? 1.4 : 1),
        borderRadius: BorderRadius.circular(2),
      ),
      child: Row(
        children: [
          // The band color, fixed across schemes (horstreporter palette).
          Container(
              key: ValueKey('auto-band-color-$band'),
              width: 4,
              color: inTable ? AppTheme.bandColor(band) : AppTheme.blend(AppTheme.bandColor(band), 0.3)),
          const SizedBox(width: 5),
          // The label at the left, the value and the beam sector at the
          // right edge of the pill, as on hf_tv.
          Expanded(
            child: FittedBox(
              fit: BoxFit.scaleDown,
              alignment: Alignment.centerLeft,
              child: Text(label, style: AppTheme.mono(13, color: text, weight: FontWeight.w700)),
            ),
          ),
          if (inTable)
            // No flex: the label takes the free width, so the value sits at
            // the right edge. The label scales down first in a narrow pill.
            Flexible(
              flex: 0,
              child: FittedBox(
                fit: BoxFit.scaleDown,
                alignment: Alignment.centerRight,
                // The value of the band survey in extra light, as the Value
                // column of the 75auto window, a dash without one. Under it
                // the beam sector of the needed stations of the band ("WSW").
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.end,
                  children: [
                    Text(entry.value == null ? '–' : '${entry.value}',
                        key: ValueKey('auto-band-value-$band'),
                        style: AppTheme.mono(10,
                                color: off || entry.value == null
                                    ? AppTheme.txtFaint
                                    : (better ? AppTheme.green : AppTheme.txt),
                                weight: FontWeight.w200)
                            .copyWith(height: 1.1)),
                    if (entry.beam != null)
                      Text(entry.beam!,
                          key: ValueKey('auto-band-beam-$band'),
                          style: AppTheme.mono(8, color: AppTheme.txtMute).copyWith(height: 1.1)),
                  ],
                ),
              ),
            ),
          const SizedBox(width: 5),
        ],
      ),
    ),
    ));
  }
}

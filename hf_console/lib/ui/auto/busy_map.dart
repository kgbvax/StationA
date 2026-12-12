/// The busy map of the 75AUTO page: how busy each slice of the passband
/// is, from `/state.station.busy_maps` (contract §5.3). One row shows the
/// periods of the next reply. A tap shows the other periods under it.
///
/// Own occupancy is drawn as bars, the remote layer as a faint bar behind
/// them, the occupied threshold as a line, the pick window as a shade, and
/// the Tx offset and the clearest offset as markers. Colors come only from
/// [AppTheme].
library;

import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../store/auto_op.dart';
import '../../store/bus_store.dart';
import '../theme.dart';
import 'auto_readouts.dart';
import 'auto_tips.dart';

/// The audio range of the map, in Hz above the dial frequency.
const busyMapLowHz = 200;
const busyMapHighHz = 3000;

/// The height of one row of the map, with its label.
const busyMapRowHeight = 34.0;

/// The busy map of the periods of the next reply, and on a tap also of the
/// other periods. Nothing while 75auto sends no map.
class BusyMapStrip extends StatefulWidget {
  const BusyMapStrip({super.key});

  @override
  State<BusyMapStrip> createState() => _BusyMapStripState();
}

class _BusyMapStripState extends State<BusyMapStrip> {
  bool _both = false;

  @override
  Widget build(BuildContext context) {
    final st = context.select<BusStore, AutoOpStation?>((s) => s.autoOp?.station);
    final next = st?.nextBusyMap;
    if (next == null || !next.drawable) return const SizedBox.shrink();
    final other = st?.otherBusyMap;
    final c = st?.nextCongestion;
    final rows = <Widget>[
      _BusyMapRow(map: next, txDf: st?.txDf, bestHz: c?.bestHz, key: const ValueKey('auto-busy-map-next')),
      if (_both && other != null && other.drawable) ...[
        const SizedBox(height: 4),
        _BusyMapRow(map: other, txDf: null, bestHz: st?.otherCongestion?.bestHz, key: const ValueKey('auto-busy-map-other')),
      ],
    ];
    final (value, sub) = busyText(st);
    return Semantics(
      label: 'Busy map. Busy $value, $sub',
      button: true,
      child: autoTip(
        'Busy map of 200 to 3000 Hz. Bars: own decodes. Faint bars: receivers around the station. '
        'Line: from here a slice counts as occupied. Shade: where 75auto can move the Tx offset. '
        'Marker TX: the Tx offset. Marker ▲: the clearest offset. Tap to show the other periods.',
        Material(
          color: Colors.transparent,
          child: InkWell(
            key: const ValueKey('auto-busy-map'),
            onTap: () => setState(() => _both = !_both),
            child: Container(
              padding: const EdgeInsets.fromLTRB(8, 4, 8, 4),
              decoration: AppTheme.cardDecoration(),
              child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.stretch, children: rows),
            ),
          ),
        ),
      ),
    );
  }
}

class _BusyMapRow extends StatelessWidget {
  final AutoOpBusyMap map;
  final int? txDf;
  final int? bestHz;

  const _BusyMapRow({super.key, required this.map, required this.txDf, required this.bestHz});

  @override
  Widget build(BuildContext context) {
    final label = '${(map.periods ?? '?').toUpperCase()}${map.next == true ? ' · NEXT' : ''}';
    return SizedBox(
      height: busyMapRowHeight,
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          SizedBox(
            width: 44,
            child: Align(
              alignment: Alignment.centerLeft,
              child: Text(label,
                  maxLines: 2,
                  style: AppTheme.display(9, color: AppTheme.txtMute, letterSpacing: 0.08).copyWith(height: 1.1)),
            ),
          ),
          Expanded(
            child: CustomPaint(
              painter: BusyMapPainter(
                map: map,
                txDf: txDf,
                bestHz: bestHz,
                bar: AppTheme.accent,
                busy: AppTheme.amber,
                remote: AppTheme.txtFaint,
                line: AppTheme.cardLineHi,
                shade: AppTheme.pane,
                tx: AppTheme.red,
                best: AppTheme.green,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// Paints one busy map over [busyMapLowHz] to [busyMapHighHz].
class BusyMapPainter extends CustomPainter {
  final AutoOpBusyMap map;
  final int? txDf;
  final int? bestHz;
  final Color bar, busy, remote, line, shade, tx, best;

  BusyMapPainter({
    required this.map,
    required this.txDf,
    required this.bestHz,
    required this.bar,
    required this.busy,
    required this.remote,
    required this.line,
    required this.shade,
    required this.tx,
    required this.best,
  });

  double _x(num hz, Size size) => (hz - busyMapLowHz) / (busyMapHighHz - busyMapLowHz) * size.width;

  @override
  void paint(Canvas canvas, Size size) {
    if (!map.drawable || size.width <= 0 || size.height <= 0) return;
    final low = map.lowHz!, bin = map.binHz!;
    final h = size.height;
    final p = Paint()..style = PaintingStyle.fill;

    // The whole range gets a faint ground, so the plot spans the full width
    // under the threshold line. The pick window gets the full shade.
    p.color = AppTheme.blend(shade, 0.45);
    canvas.drawRect(Rect.fromLTRB(0, 0, size.width, h), p);
    final pl = map.pickLowHz, ph = map.pickHighHz;
    if (pl != null && ph != null && ph > pl) {
      p.color = shade;
      canvas.drawRect(Rect.fromLTRB(_x(pl, size), 0, _x(ph, size), h), p);
    }

    void bars(List<int> values, Color color, {Color? hot}) {
      for (var i = 0; i < values.length; i++) {
        final from = low + i * bin, to = from + bin;
        if (to <= busyMapLowHz || from >= busyMapHighHz) continue;
        final v = values[i].clamp(0, 100);
        if (v == 0) continue;
        final x0 = _x(from.clamp(busyMapLowHz, busyMapHighHz), size);
        final x1 = _x(to.clamp(busyMapLowHz, busyMapHighHz), size);
        p.color = hot != null && v >= (map.occupiedPct ?? 101) ? hot : color;
        canvas.drawRect(Rect.fromLTRB(x0, h - h * v / 100, x1 - 0.5 < x0 ? x1 : x1 - 0.5, h), p);
      }
    }

    final r = map.remoteOccPct;
    if (r != null) bars(r, remote.withValues(alpha: 0.45));
    bars(map.occPct!, bar, hot: busy);

    final occ = map.occupiedPct;
    if (occ != null && occ > 0 && occ <= 100) {
      final y = h - h * occ / 100;
      canvas.drawLine(Offset(0, y), Offset(size.width, y), Paint()..color = line..strokeWidth = 1);
    }

    final b = bestHz ?? 0;
    if (b >= busyMapLowHz && b <= busyMapHighHz) {
      final x = _x(b, size);
      final path = Path()
        ..moveTo(x, h - 7)
        ..lineTo(x - 4, h)
        ..lineTo(x + 4, h)
        ..close();
      canvas.drawPath(path, Paint()..color = best);
    }

    final t = txDf;
    if (t != null && t >= busyMapLowHz && t <= busyMapHighHz) {
      final w = (map.widthHz ?? 0) > 0 ? map.widthHz! : 50;
      final x0 = _x(t, size), x1 = _x(t + w, size);
      final s = Paint()
        ..color = tx
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1.5;
      canvas.drawRect(Rect.fromLTRB(x0, 0.75, x1 < x0 + 2 ? x0 + 2 : x1, h - 0.75), s);
    }
  }

  @override
  bool shouldRepaint(BusyMapPainter old) =>
      old.map != map || old.txDf != txDf || old.bestHz != bestHz || old.bar != bar || old.tx != tx;
}

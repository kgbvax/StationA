/// The readout row of the 75AUTO page: mode (band and digimode), dial,
/// how busy the passband is, and the QSO rate. The DX station is the DX card. The transmit box with
/// the slot bar ([AutoTransmitBox]) is in the status strip of the top bar.
///
/// A missing value shows `?`. The page never puts a definite value in the
/// place of missing data.
library;

import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../store/auto_op.dart';
import '../../store/auto_rate.dart';
import '../../store/bus_store.dart';
import '../theme.dart';
import 'auto_live.dart';
import 'auto_tips.dart';

/// The height of the readout row. It fits the label and the value of Mode
/// and Dial with no space between them.
const autoReadoutRowHeight = 50.0;

/// The QSO stages in order (contract §5.3, `station.qso_stage`).
const qsoStages = ['CALL', 'RPT', 'R+RPT', 'RR73', 'LOG'];

/// What the message of each QSO stage is, for the tooltips.
const _stageMeaning = {
  'CALL': 'the call with the locator',
  'RPT': 'the signal report',
  'R+RPT': 'the report back with R',
  'RR73': 'RR73 or RRR, the end of the QSO',
  'LOG': 'the QSO in the log',
};

/// The tooltip of the QSO stage chip [stage] in [state], from [view] now:
/// what the stage is and where the QSO with the DX call is. The lit chip
/// says who sent the message, quotes it when the view has it, and gives the
/// try or the repeat count. [live] false adds that the data is not fresh.
String qsoStageTip(String stage, AutoStageState state, AutoOpView? view, {bool live = true}) {
  final st = view?.station;
  final call = st?.dxCall ?? '';
  final meaning = _stageMeaning[stage] ?? stage;
  final head = '$stage ($meaning)';
  final String body;
  if (call.isEmpty) {
    body = '$head: no DX call.';
  } else {
    switch (state) {
      case AutoStageState.next:
        body = '$head: next. No message passed with $call yet; 75auto is about to call or answer it.';
      case AutoStageState.done:
        body = '$head: done with $call.';
      case AutoStageState.dark:
        body = st?.qsoStage == 'NEXT' || (st?.qsoStage ?? '').isEmpty
            ? '$head: not reached with $call.'
            : '$head: not reached with $call. Now at ${st!.qsoStage}.';
      case AutoStageState.current:
        if (stage == 'LOG') {
          body = '$head: the QSO with $call is in the log${st?.band == null ? '' : ' on ${st!.band}'}.';
        } else {
          final parts = <String>[];
          switch (st?.qsoStageFrom) {
            case 'me':
              final text = _lastSent(view, call);
              parts.add(text == null ? '75auto sent this to $call.' : '75auto sent "$text".');
            case 'dx':
              final d = _lastHeard(view, call);
              final snr = d?.snr == null ? '' : ', ${d!.snr} dB';
              parts.add(d?.text == null ? '$call sent this to us.' : '$call sent "${d!.text}"$snr.');
            default:
              parts.add('The newest message with $call.');
          }
          final rpt = st?.repeatCount ?? 0;
          final tries = st?.tryCount ?? 0;
          if (rpt > 0) {
            parts.add('Repeat $rpt of the latest message.');
          } else if (tries > 0) {
            parts.add('Call $tries without an answer.');
          }
          body = '$head: ${parts.join(' ')}';
        }
    }
  }
  return live ? body : '$body The data is not fresh, so this can be an old stage.';
}

/// The text of the newest transmitted line to [call], or null.
String? _lastSent(AutoOpView? view, String call) {
  AutoOpTxLine? best;
  for (final t in view?.txLines ?? const <AutoOpTxLine>[]) {
    final text = t.text;
    if (text == null || !text.split(' ').contains(call)) continue;
    if (best == null || (t.periodStartMs ?? 0) >= (best.periodStartMs ?? 0)) best = t;
  }
  return best?.text;
}

/// The newest decode from [call] to this station, or null.
AutoOpDecode? _lastHeard(AutoOpView? view, String call) {
  AutoOpDecode? best;
  for (final d in view?.decodes ?? const <AutoOpDecode>[]) {
    if (d.call != call || !d.toMe || d.text == null) continue;
    if (best == null || (d.periodStartMs ?? 0) >= (best.periodStartMs ?? 0)) best = d;
  }
  return best;
}

class AutoReadouts extends StatelessWidget {
  /// Two rows for a portrait phone instead of one row.
  final bool twoRows;

  /// The phone: band, mode and frequency in one row, BUSY under them, no
  /// rate.
  final bool phone;

  const AutoReadouts({super.key, this.twoRows = false, this.phone = false});

  @override
  Widget build(BuildContext context) {
    final st = context.select<BusStore, AutoOpStation?>((s) => s.autoOp?.station);
    const gap = SizedBox(width: 4);
    final band = _Readout(
      label: 'Mode',
      value: st?.band ?? '?',
      sub: st?.mode ?? '?',
    );
    final frequency = _Readout(
      label: 'Frequency',
      value: st?.dialHz == null ? '?' : dialText(st!.dialHz!),
      sub: 'TX DF ${st?.txDf ?? '?'}',
    );
    const rate = _RateReadout();
    final busy = _BusyReadout(station: st);
    if (phone) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          SizedBox(
            height: autoReadoutRowHeight,
            child: Row(children: [
              Expanded(
                  flex: 3,
                  child: _Readout(label: 'Band', value: st?.band ?? '?')),
              gap,
              Expanded(
                  flex: 3,
                  child: _Readout(label: 'Mode', value: st?.mode ?? '?')),
              gap,
              Expanded(
                  flex: 6,
                  child: _Readout(
                      label: 'Frequency',
                      value: st?.dialHz == null ? '?' : dialText(st!.dialHz!))),
            ]),
          ),
          const SizedBox(height: 4),
          SizedBox(height: autoReadoutRowHeight, child: busy),
        ],
      );
    }
    if (twoRows) {
      return Column(
        children: [
          SizedBox(
            height: autoReadoutRowHeight,
            child: Row(children: [
              Expanded(flex: 2, child: band),
              gap,
              Expanded(flex: 4, child: frequency),
            ]),
          ),
          const SizedBox(height: 4),
          SizedBox(
            height: autoReadoutRowHeight,
            child: Row(children: [
              Expanded(flex: 2, child: busy),
              gap,
              const Expanded(flex: 4, child: rate),
            ]),
          ),
        ],
      );
    }
    return Row(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        SizedBox(width: 92, child: band),
        gap,
        SizedBox(width: 196, child: frequency),
        gap,
        SizedBox(width: 150, child: busy),
        gap,
        const Expanded(child: rate),
      ],
    );
  }
}

/// The occupancy at the Tx offset from which the BUSY box shows the TX
/// value in amber. It only marks the value: 75auto does not act on it.
const busyTxWarnPct = 50;

/// The text of the BUSY box for [st]: the value and the small text after
/// it. The value is the occupied share of the passband in the periods of
/// the next reply, the small text the occupancy at the Tx offset and, when
/// a clearer offset exists, that offset. "?" when 75auto sends no
/// congestion (older 75auto or unknown mode), "–" before the first
/// received period.
(String, String) busyText(AutoOpStation? st) {
  final c = st?.nextCongestion;
  if (c == null || c.occupiedPct == null) return ('?', 'no data');
  if ((c.receivedPeriods ?? 0) == 0 || (c.weightPct ?? 0) == 0) return ('–', 'no RX yet');
  final tx = c.txCostPct;
  var sub = 'TX ${tx == null ? '?' : '$tx%'}';
  final best = c.bestHz ?? 0;
  if (tx != null && best > 0 && best != st?.txDf && (c.bestCostPct ?? 100) < tx) sub += ' → $best';
  return ('${c.occupiedPct}%', sub);
}

/// The tooltip of the BUSY box for [st].
String busyTip(AutoOpStation? st) {
  const head = 'BUSY: how much of 200 to 3000 Hz stations occupied in the last 6 minutes, '
      'from the decodes of 75auto. Newer periods weigh more. The rules can move the Tx offset of a CQ to a clearer offset.';
  final c = st?.nextCongestion;
  if (c == null) return '$head No data: 75auto sends no congestion while the mode is unknown, and an older 75auto sends none.';
  final o = st?.otherCongestion;
  final parts = <String>[head];
  parts.add('In the ${c.periods ?? '?'} periods, in which a reply goes out next: '
      '${c.occupiedPct ?? '?'}% occupied, from ${c.receivedPeriods ?? '?'} received periods '
      '(data ${c.weightPct ?? '?'}% fresh).');
  if (o != null) parts.add('In the ${o.periods ?? '?'} periods: ${o.occupiedPct ?? '?'}% occupied.');
  parts.add('TX: ${c.txCostPct ?? '?'}% occupancy at the Tx offset ${st?.txDf ?? '?'} Hz, '
      'the nearest station ${c.txClearanceHz ?? '?'} Hz away (200 or more: clear). '
      'Amber from $busyTxWarnPct%.');
  final best = c.bestHz ?? 0;
  if (best > 0) {
    final plan = c.bestInBandPlan == false ? ', outside the band plan' : '';
    parts.add('Clearest offset: $best Hz, ${c.bestCostPct ?? '?'}% occupied, '
        '${c.bestClearanceHz ?? '?'} Hz to the nearest station$plan.');
  }
  return parts.join(' ');
}

/// The BUSY box: the occupied share of the passband and the occupancy at
/// the Tx offset, in the periods of the next reply.
class _BusyReadout extends StatelessWidget {
  final AutoOpStation? station;

  const _BusyReadout({required this.station});

  @override
  Widget build(BuildContext context) {
    final (value, sub) = busyText(station);
    final tx = station?.nextCongestion?.txCostPct;
    final warn = value != '?' && value != '–' && tx != null && tx >= busyTxWarnPct;
    return autoTip(
      busyTip(station),
      _Box(
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisAlignment: MainAxisAlignment.spaceBetween,
          children: [
            Text('BUSY', maxLines: 1, style: _labelStyle()),
            FittedBox(
              fit: BoxFit.scaleDown,
              alignment: Alignment.centerLeft,
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.baseline,
                textBaseline: TextBaseline.alphabetic,
                children: [
                  Text(value,
                      key: const ValueKey('auto-busy-value'),
                      maxLines: 1,
                      style: AppTheme.mono(23, weight: FontWeight.w600).copyWith(height: 1.1)),
                  const SizedBox(width: 8),
                  Text(sub,
                      key: const ValueKey('auto-busy-sub'),
                      maxLines: 1,
                      style: AppTheme.mono(11, color: warn ? AppTheme.amber : AppTheme.txtMute)),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

TextStyle _labelStyle() => AppTheme.display(11, color: AppTheme.txtMute, letterSpacing: 0.1).copyWith(height: 1.15);

class _Box extends StatelessWidget {
  final Widget child;

  const _Box({required this.child});

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.fromLTRB(10, 3, 10, 4),
      decoration: BoxDecoration(
        color: AppTheme.card,
        border: Border.all(color: AppTheme.cardLine),
      ),
      child: child,
    );
  }
}

class _Readout extends StatelessWidget {
  final String label;
  final String value;

  /// The small text after the value. Null: none.
  final String? sub;

  const _Readout({required this.label, required this.value, this.sub});

  @override
  Widget build(BuildContext context) {
    return _Box(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisAlignment: MainAxisAlignment.spaceBetween,
        children: [
          Text(label.toUpperCase(), maxLines: 1, style: _labelStyle()),
          FittedBox(
            fit: BoxFit.scaleDown,
            alignment: Alignment.centerLeft,
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.baseline,
              textBaseline: TextBaseline.alphabetic,
              children: [
                Text(value, maxLines: 1, style: AppTheme.mono(23, weight: FontWeight.w600).copyWith(height: 1.1)),
                if (sub != null) ...[
                  const SizedBox(width: 8),
                  Text(sub!, maxLines: 1, style: AppTheme.mono(11, color: AppTheme.txtMute)),
                ],
              ],
            ),
          ),
        ],
      ),
    );
  }
}

/// The state of one QSO stage chip.
enum AutoStageState {
  /// After the current stage, or no stage known.
  dark,

  /// Before the current stage: green.
  done,

  /// The current stage: filled accent, key `auto-stage-now`.
  current,

  /// The CALL chip while the stage is NEXT: accent text and a double-width
  /// accent border, no fill.
  next,
}

/// One QSO stage chip. The current chip can show the sender arrow before
/// the label: → for our message, ← for the DX's. Every chip keeps the space
/// of the arrow, so the row has the same width whatever the stage and the
/// sender.
class AutoStageChip extends StatelessWidget {
  final String label;
  final AutoStageState state;

  /// `→`, `←`, or null for no arrow.
  final String? arrow;

  const AutoStageChip(this.label, {super.key, required this.state, this.arrow});

  static const _arrows = ['→', '←'];

  @override
  Widget build(BuildContext context) {
    final current = state == AutoStageState.current;
    final next = state == AutoStageState.next;
    final (Color line, Color text) = switch (state) {
      AutoStageState.current => (AppTheme.accent, AppTheme.activeButtonText),
      AutoStageState.next => (AppTheme.accent, AppTheme.accent),
      AutoStageState.done => (AppTheme.green, AppTheme.green),
      AutoStageState.dark => (AppTheme.cardLineHi, AppTheme.txtFaint),
    };
    final style = AppTheme.mono(10, color: text, weight: FontWeight.w600);
    final shown = current && _arrows.contains(arrow) ? arrow : null;
    return Container(
      key: current ? const ValueKey('auto-stage-now') : null,
      // The double border of the next style takes 1 px of the padding, so
      // the chip keeps its size.
      padding: next
          ? const EdgeInsets.symmetric(horizontal: 3, vertical: 0)
          : const EdgeInsets.symmetric(horizontal: 4, vertical: 1),
      decoration: BoxDecoration(
        color: current ? AppTheme.accent : null,
        border: Border.all(color: line, width: next ? 2 : 1),
        borderRadius: BorderRadius.circular(3),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          // Both arrows stay in the layout, invisible, so the space is the
          // same on every chip.
          Stack(
            alignment: Alignment.center,
            children: [
              for (final a in _arrows)
                if (a != shown) Opacity(opacity: 0, child: Text(a, style: style)),
              if (shown != null) Text(shown, key: const ValueKey('auto-stage-arrow'), style: style),
            ],
          ),
          const SizedBox(width: 2),
          Text(label, style: style),
        ],
      ),
    );
  }
}

/// The transmit box of the status strip, as on hf_tv: TX or RX, a warning
/// while WSJT-X still sends after a stop, and the slot bar in one line as
/// tall as the pills. Live TX is red, with a red border. The bar runs on
/// the local clock from `slot_offset_ms` and freezes, faint, while the data
/// is not fresh.
class AutoTransmitBox extends StatelessWidget {
  const AutoTransmitBox({super.key});

  @override
  Widget build(BuildContext context) {
    final st = context.select<BusStore, AutoOpStation?>((s) => s.autoOp?.station);
    final stopUnconfirmed = context.select<BusStore, bool?>((s) => s.autoOp?.stopUnconfirmed) == true;
    final reduced = MediaQuery.maybeDisableAnimationsOf(context) ?? false;
    return AutoTicker(
      period: Duration(milliseconds: reduced ? 1000 : 100),
      builder: (context, live) {
        final tx = st?.transmitting;
        final lit = tx == true && live.live;
        final String value;
        final Color valueColor;
        if (tx == null) {
          value = 'TX ?';
          valueColor = AppTheme.txtMute;
        } else if (tx) {
          value = 'TX';
          valueColor = live.live ? AppTheme.red : AppTheme.blend(AppTheme.red, 0.55);
        } else {
          value = 'RX';
          valueColor = AppTheme.txtMute;
        }
        var frac = 0.0;
        final off = live.slotOffsetMs;
        final period = live.periodMs;
        if (off != null && period != null && period > 0) {
          final ms = reduced ? off - off % 1000 : off;
          frac = (ms / period).clamp(0.0, 1.0);
        }
        final barColor = !live.live ? AppTheme.txtFaint : (tx == true ? AppTheme.red : AppTheme.accent);
        return Container(
          key: const ValueKey('auto-transmit'),
          height: 36,
          padding: const EdgeInsets.symmetric(horizontal: 10),
          decoration: BoxDecoration(
            color: AppTheme.pane,
            border: Border.all(color: lit ? AppTheme.red : AppTheme.cardLine, width: lit ? 1.4 : 1),
            borderRadius: BorderRadius.circular(4),
          ),
          child: LayoutBuilder(builder: (context, c) => Row(
            children: [
              // As wide as its text, so the slot bar fills the rest to the
              // end of the box. In a narrow strip the text scales down
              // rather than overflow; the warning gets most of the room.
              ConstrainedBox(
                constraints: BoxConstraints(maxWidth: c.maxWidth * (stopUnconfirmed ? 0.8 : 0.5)),
                child: FittedBox(
                  fit: BoxFit.scaleDown,
                  alignment: Alignment.centerLeft,
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.baseline,
                    textBaseline: TextBaseline.alphabetic,
                    children: [
                      Text(value,
                          key: const ValueKey('auto-tx'),
                          maxLines: 1,
                          style: AppTheme.mono(16, color: valueColor, weight: FontWeight.w700)),
                      // No "TX OFF": RX already says it.
                      if (stopUnconfirmed) ...[
                        const SizedBox(width: 10),
                        Text('WSJT-X STILL SENDING',
                            maxLines: 1, style: AppTheme.mono(11, color: AppTheme.red, weight: FontWeight.w700)),
                      ],
                    ],
                  ),
                ),
              ),
              const SizedBox(width: 10),
              Expanded(
                child: Container(
                  key: const ValueKey('auto-slot-bar'),
                  height: 7,
                  decoration: BoxDecoration(
                    color: AppTheme.pane,
                    border: Border.all(color: AppTheme.cardLineHi),
                    borderRadius: BorderRadius.circular(2),
                  ),
                  alignment: Alignment.centerLeft,
                  child: FractionallySizedBox(
                    widthFactor: frac,
                    heightFactor: 1,
                    child: ColoredBox(color: barColor),
                  ),
                ),
              ),
            ],
          )),
        );
      },
    );
  }
}

/// The text of the RATE box for [v]: the value and the small text after it.
/// No value: "?" without a band, "–" while the band has less than
/// [autoRateMinTime].
(String, String) rateText(AutoRateValue? v) {
  if (v == null) return ('?', 'no data yet');
  final minutes = v.covered.inMinutes;
  final time = v.covered >= autoRateWindow ? '${autoRateWindow.inMinutes} min' : '$minutes min';
  if (v.rate == null) return ('–', '/h · $time');
  return ('${v.rate!.round()}', '/h · $time');
}

/// The RATE box: logged QSOs per hour on the current band, as a moving
/// average over the last [autoRateWindow], and a graph of the rate over
/// the last [autoRateSpan]. The value is in the neutral readout color (a
/// band color such as the red of 10m reads as an alarm). The points and the
/// QSO ticks are in the color of their band, so a band change shows as a
/// change of color.
class _RateReadout extends StatelessWidget {
  const _RateReadout();

  @override
  Widget build(BuildContext context) {
    // A new view brings new QSOs and moves the time on.
    context.select<BusStore, AutoOpView?>((s) => s.autoOp);
    final history = context.read<BusStore>().autoRate;
    final now = history.nowMs;
    final value = now == null ? null : history.rateAt(now);
    final points = now == null ? const <AutoRatePoint>[] : history.points(now);
    final qsos = now == null
        ? const <AutoRateQso>[]
        : history.qsos.where((q) => q.timeMs > now - autoRateSpan.inMilliseconds && q.timeMs <= now).toList();
    final (text, sub) = rateText(value);
    final tip = 'Logged QSOs per hour on the current band, as the mean of the last '
        '${autoRateWindow.inMinutes} minutes on that band. The graph shows the last '
        '${autoRateSpan.inMinutes} minutes in the color of the band; a tick is one QSO. '
        'The console collects the QSOs while it runs, so after a start it shows less time.';
    return autoTip(
      tip,
      _Box(
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisAlignment: MainAxisAlignment.spaceBetween,
              children: [
                Text('RATE', maxLines: 1, style: _labelStyle()),
                FittedBox(
                  fit: BoxFit.scaleDown,
                  alignment: Alignment.centerLeft,
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.baseline,
                    textBaseline: TextBaseline.alphabetic,
                    children: [
                      Text(text,
                          key: const ValueKey('auto-rate-value'),
                          maxLines: 1,
                          style: AppTheme.mono(23, color: value?.rate == null ? AppTheme.txtMute : null, weight: FontWeight.w600)
                              .copyWith(height: 1.1)),
                      const SizedBox(width: 6),
                      Text(sub,
                          key: const ValueKey('auto-rate-sub'),
                          maxLines: 1,
                          style: AppTheme.mono(11, color: AppTheme.txtMute)),
                    ],
                  ),
                ),
              ],
            ),
            const SizedBox(width: 10),
            Expanded(
              child: Padding(
                padding: const EdgeInsets.only(top: 3),
                child: CustomPaint(
                  key: const ValueKey('auto-rate-graph'),
                  painter: _RatePainter(points: points, qsos: qsos, nowMs: now ?? 0),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _RatePainter extends CustomPainter {
  final List<AutoRatePoint> points;
  final List<AutoRateQso> qsos;
  final int nowMs;

  _RatePainter({required this.points, required this.qsos, required this.nowMs});

  /// The top of the scale: at least 30/h, else the peak, up to the next 10.
  static double scaleOf(List<AutoRatePoint> points) {
    var peak = 0.0;
    for (final p in points) {
      if (p.rate > peak) peak = p.rate;
    }
    return peak <= 30 ? 30 : (peak / 10).ceil() * 10.0;
  }

  @override
  void paint(Canvas canvas, Size size) {
    if (size.width <= 0 || size.height <= 0) return;
    const tick = 4.0;
    final plotH = size.height - tick - 2;
    final span = autoRateSpan.inMilliseconds;
    final start = nowMs - span;
    double x(int t) => (t - start) / span * size.width;
    final top = scaleOf(points);
    double y(double r) => plotH - (r / top).clamp(0.0, 1.0) * plotH;

    // The base line and the scale.
    final grid = Paint()
      ..color = AppTheme.cardLine
      ..strokeWidth = 1;
    canvas.drawLine(Offset(0, plotH), Offset(size.width, plotH), grid);
    final label = TextPainter(
      text: TextSpan(text: '${top.round()}', style: AppTheme.mono(9, color: AppTheme.txtFaint)),
      textDirection: TextDirection.ltr,
    )..layout();
    label.paint(canvas, const Offset(0, -2));
    label.dispose();

    // The rate: a line from point to point, in the band color of the later
    // point. A gap in the history leaves a gap in the line.
    final line = Paint()
      ..strokeWidth = 1.6
      ..strokeCap = StrokeCap.round;
    final dot = Paint();
    for (var i = 0; i < points.length; i++) {
      final p = points[i];
      final c = AppTheme.bandColor(p.band);
      if (i > 0 && p.timeMs - points[i - 1].timeMs <= 60000) {
        final q = points[i - 1];
        canvas.drawLine(Offset(x(q.timeMs), y(q.rate)), Offset(x(p.timeMs), y(p.rate)), line..color = c);
      }
      canvas.drawCircle(Offset(x(p.timeMs), y(p.rate)), i == points.length - 1 ? 2.4 : 1.2, dot..color = c);
    }

    // One tick under the base line for each logged QSO.
    final mark = Paint()..strokeWidth = 1.4;
    for (final q in qsos) {
      final qx = x(q.timeMs);
      canvas.drawLine(Offset(qx, plotH + 2), Offset(qx, plotH + 2 + tick), mark..color = AppTheme.bandColor(q.band));
    }
  }

  @override
  bool shouldRepaint(_RatePainter old) => true;
}

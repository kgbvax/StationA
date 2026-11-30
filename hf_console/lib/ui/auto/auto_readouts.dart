/// The readout row of the 75AUTO page: mode (band and digimode), dial,
/// and the transmit box with the slot bar. The DX station is the DX card.
///
/// A missing value shows `?`. The page never puts a definite value in the
/// place of missing data.
library;

import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../store/auto_op.dart';
import '../../store/bus_store.dart';
import '../theme.dart';
import 'auto_live.dart';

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

  const AutoReadouts({super.key, this.twoRows = false});

  @override
  Widget build(BuildContext context) {
    final st = context.select<BusStore, AutoOpStation?>((s) => s.autoOp?.station);
    const gap = SizedBox(width: 4);
    final band = _Readout(
      label: 'Mode',
      value: st?.band ?? '?',
      sub: st?.mode ?? '?',
    );
    final dial = _Readout(
      label: 'Dial',
      value: st?.dialHz == null ? '?' : dialText(st!.dialHz!),
      sub: 'TX DF ${st?.txDf ?? '?'}',
    );
    final tx = _TransmitReadout(station: st);
    if (twoRows) {
      return Column(
        children: [
          SizedBox(
            height: autoReadoutRowHeight,
            child: Row(children: [
              Expanded(flex: 2, child: band),
              gap,
              Expanded(flex: 4, child: dial),
            ]),
          ),
          const SizedBox(height: 4),
          SizedBox(height: autoReadoutRowHeight, child: tx),
        ],
      );
    }
    return Row(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        SizedBox(width: 92, child: band),
        gap,
        SizedBox(width: 196, child: dial),
        gap,
        Expanded(child: tx),
      ],
    );
  }
}

TextStyle _labelStyle() => AppTheme.display(11, color: AppTheme.txtMute, letterSpacing: 0.1).copyWith(height: 1.15);

class _Box extends StatelessWidget {
  final Widget child;
  final Color? border;

  const _Box({required this.child, this.border});

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.fromLTRB(10, 3, 10, 4),
      decoration: BoxDecoration(
        color: AppTheme.card,
        border: Border.all(color: border ?? AppTheme.cardLine, width: border == null ? 1 : 1.4),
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

/// The transmit box, without a title: TX or RX, a warning while WSJT-X still sends after a
/// stop, and the slot bar. Live TX is red. The bar runs on the local clock from
/// `slot_offset_ms` and freezes, faint, while the data is not fresh.
class _TransmitReadout extends StatelessWidget {
  final AutoOpStation? station;

  const _TransmitReadout({required this.station});

  @override
  Widget build(BuildContext context) {
    final st = station;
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
        return _Box(
          border: lit ? AppTheme.red : null,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisAlignment: MainAxisAlignment.spaceBetween,
            children: [
              FittedBox(
                fit: BoxFit.scaleDown,
                alignment: Alignment.centerLeft,
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.baseline,
                  textBaseline: TextBaseline.alphabetic,
                  children: [
                    Text(value, key: const ValueKey('auto-tx'), style: AppTheme.mono(20, color: valueColor, weight: FontWeight.w700).copyWith(height: 1.1)),
                    // No "TX OFF": RX already says it.
                    if (stopUnconfirmed) ...[
                      const SizedBox(width: 12),
                      Text('WSJT-X STILL SENDING',
                          style: AppTheme.mono(12, color: AppTheme.red, weight: FontWeight.w700)),
                    ],
                  ],
                ),
              ),
              Container(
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
            ],
          ),
        );
      },
    );
  }
}

/// The status part of the top bar of the 75AUTO page: the session pill
/// (with REPLAY; no pill while the session runs and 75auto is online), the
/// mode and presence chip, the transmit box with the slot bar
/// ([AutoTransmitBox], as on hf_tv), and the age of the data from bwpc. No
/// clock: the room goes to the status.
///
/// In landscape the strip sits in the one row of the console top bar, and
/// the transmit box fills the space between the pills and the age. When the
/// row is too narrow, the age pill drops its host. In portrait the pills
/// wrap under the top bar, with the transmit box on a line of its own.
///
/// A tap on the mode and presence chip sends `touch`: it counts as operator
/// presence at 75auto. It goes out only under the same gate as the other
/// commands of the page. On a phone in portrait the strip has no mode chip:
/// the presence card (`presence_card.dart`) shows the mode and the time,
/// and its RENEW PRESENCE button sends the touch. Nothing else sends one.
library;

import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../store/auto_op.dart';
import '../../store/bus_store.dart';
import '../theme.dart';
import 'auto_commands.dart';
import 'auto_live.dart';
import 'auto_readouts.dart' show AutoTransmitBox;
import 'auto_tips.dart';
import 'presence_card.dart';

class AutoStatusStrip extends StatelessWidget {
  /// One row with items dropped when narrow (landscape top bar), or a wrap
  /// (portrait).
  final bool oneRow;

  /// The mode and presence chip. Off on a phone in portrait, where the
  /// presence card shows them.
  final bool showMode;

  /// The age of the data only when it is a warning: retained, stale, no
  /// data, or fresh but 3 s or older. For the phone.
  final bool quietAge;

  /// The transmit box under the pills. Off on the phone, which has
  /// [AutoStatusBlock].
  final bool showTransmit;

  const AutoStatusStrip(
      {super.key, this.oneRow = true, this.showMode = true, this.quietAge = false, this.showTransmit = true});

  @override
  Widget build(BuildContext context) {
    final cmd = context.watch<AutoCommander?>();
    return AutoTicker(
      builder: (context, live) {
        final store = context.read<BusStore>();
        VoidCallback? touch;
        if (cmd != null && autoGateOf(store, live, keyStored: cmd.keyStored).operate == null) {
          touch = () => cmd.send(AutoControl.presence, null);
        }
        final items = _items(store, live, touch);
        if (!oneRow) {
          // The pills at the left. The age of the data is plain text at the
          // right edge, on the middle line of the pills: it shows, and a tap
          // does nothing, so it must not look like a button.
          final left = [for (final i in items) if (!i.right) i.pill];
          final right = [for (final i in items) if (i.right) i.asBare().pill];
          return Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                crossAxisAlignment: CrossAxisAlignment.center,
                children: [
                  Expanded(child: Wrap(spacing: 6, runSpacing: 6, children: left)),
                  for (final r in right) ...[const SizedBox(width: 6), r],
                ],
              ),
              if (showTransmit) ...const [SizedBox(height: 6), AutoTransmitBox()],
            ],
          );
        }
        return LayoutBuilder(builder: (context, c) => _row(items, c.maxWidth));
      },
    );
  }

  /// The least width of the transmit box in the row.
  static const _transmitMin = 140.0;

  /// The items that fit in [width], left group at the start, the transmit
  /// box in the middle, and right group at the end.
  Widget _row(List<_Item> items, double width) {
    const gap = 6.0;
    final shown = [...items];
    double total() => shown.fold(_transmitMin + gap, (w, i) => w + i.width + gap);
    // The order in which items leave a narrow row.
    for (final drop in const ['age-host']) {
      if (total() <= width) break;
      if (drop == 'age-host') {
        final i = shown.indexWhere((e) => e.id == 'age');
        if (i >= 0 && shown[i].short != null) shown[i] = shown[i].short!;
      } else {
        shown.removeWhere((e) => e.id == drop);
      }
    }
    final left = shown.where((e) => !e.right).toList();
    final right = shown.where((e) => e.right).toList();
    if (total() > width) {
      // Still too wide: scale the row down rather than cut a pill.
      return FittedBox(
        fit: BoxFit.scaleDown,
        alignment: Alignment.centerLeft,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final i in left) ...[i.pill, const SizedBox(width: gap)],
            const SizedBox(width: _transmitMin, child: AutoTransmitBox()),
            for (final i in right) ...[const SizedBox(width: gap), i.pill],
          ],
        ),
      );
    }
    return ClipRect(
      child: Row(
        children: [
          for (final i in left) ...[i.pill, const SizedBox(width: gap)],
          const Expanded(child: AutoTransmitBox()),
          for (final i in right) ...[const SizedBox(width: gap), i.pill],
        ],
      ),
    );
  }

  List<_Item> _items(BusStore store, AutoLive live, VoidCallback? touch) {
    final view = store.autoOp;
    final status = store.slots[autoOpSlot]?.status;
    final items = <_Item>[];

    // Session state, or 75auto offline with the time it went dark.
    if (status == 'offline') {
      final since = store.slots[autoOpSlot]?.statusChangedAt;
      items.add(_Item('session', '75AUTO OFFLINE${since == null ? '' : ' since ${utcHmsOf(since)}'}', AppTheme.red,
          dot: AppTheme.red, key: const ValueKey('auto-session')));
    } else if (status == null && view == null) {
      items.add(_Item('session', '75AUTO ?', AppTheme.txtMute, key: const ValueKey('auto-session')));
    } else if (view?.session?.state != 'running' || status != 'online') {
      // A running session needs no pill: the page itself shows it runs.
      // Offline, connecting, ended and unknown keep their pill.
      final state = view?.session?.state;
      final (text, color) = switch (state) {
        'running' => ('RUNNING', AppTheme.green),
        'connecting' => ('CONNECTING', AppTheme.amber),
        'ended' => ('ENDED', AppTheme.txtMute),
        'not-started' => ('NOT STARTED', AppTheme.txtMute),
        null => ('SESSION ?', AppTheme.txtMute),
        _ => (state.toUpperCase(), AppTheme.txtMute),
      };
      items.add(_Item('session', text, color, dot: color, key: const ValueKey('auto-session')));
    }
    if (view?.session?.source == 'replay') {
      items.add(_Item('replay', 'REPLAY', AppTheme.amber, filled: true, key: const ValueKey('auto-replay')));
    }

    // Mode and presence. A missing mode is "?", never AUTO.
    if (showMode) items.add(_modeItem(view, live).withTap(touch));


    // Age of the data from bwpc.
    final host = store.autoOpMeta?.host ?? '75auto';
    switch (live.data) {
      case AutoData.none:
        items.add(_Item('age', 'NO DATA', AppTheme.txtMute, right: true, key: const ValueKey('auto-age')));
      case AutoData.retained:
        final ts = live.ts;
        final text = ts == null ? 'RETAINED' : 'RETAINED ${tsHms(ts)}';
        items.add(_Item('age', text, AppTheme.amber, right: true, key: const ValueKey('auto-age')));
      case AutoData.fresh:
        final age = live.age!;
        final late = age >= const Duration(seconds: 3);
        if (quietAge && !late) break;
        final color = late ? AppTheme.amber : AppTheme.txtMute;
        // A fixed width, so the pill does not change size with each new age.
        final full = _Item('age', '$host · ${ageText(age)}', color,
            right: true, key: const ValueKey('auto-age'), widthOf: '$host · 88.8 min');
        items.add(full.withShort(
            _Item('age', ageText(age), color, right: true, key: const ValueKey('auto-age'), widthOf: '88.8 min')));
      case AutoData.stale:
        final age = live.age;
        final text = age == null ? 'DATA STALE' : 'DATA STALE · ${ageText(age)}';
        items.add(_Item('age', text, AppTheme.red, right: true, key: const ValueKey('auto-age')));
    }
    return items;
  }

  _Item _modeItem(AutoOpView? view, AutoLive live) {
    const key = ValueKey('auto-mode');
    final mode = view?.session?.mode;
    switch (mode) {
      case 'observe':
        return _Item('mode', 'OBSERVE', AppTheme.accent, key: key);
      case 'confirm':
        return _Item('mode', 'CONFIRM', AppTheme.accent, key: key);
      case 'auto':
        final end = view?.presenceEndMs;
        final now = live.nowMs;
        if (end == null || end <= 0 || now == null) {
          return _Item('mode', 'AUTO · PRESENCE ?', AppTheme.accent, key: key);
        }
        final left = end - now;
        if (left <= 0) {
          return _Item('mode', 'AUTO · PRESENCE 00:00 · HALT ARMED', AppTheme.amber, key: key);
        }
        final mmss = presenceMmss(left);
        // The countdown stops while the data is not fresh: the faint color
        // says that it does not move.
        return _Item('mode', 'AUTO · PRESENCE $mmss', live.live ? AppTheme.accent : AppTheme.txtFaint, key: key);
      default:
        return _Item('mode', 'MODE ?', AppTheme.txtMute, key: key);
    }
  }
}

/// One pill of the strip with its measured width.
class _Item {
  final String id;
  final String text;
  final Color color;
  final Color? dot;
  final bool right;
  final bool filled;

  /// No border: plain text, for UTC.
  final bool bare;
  final double size;
  final Key? key;
  final _Item? short;

  /// A tap on the pill. Null for a pill that only shows.
  final VoidCallback? onTap;

  /// A template text that sets the width of the pill, so it keeps one
  /// width while its text changes. Null: the width follows the text.
  final String? widthOf;

  _Item(this.id, this.text, this.color,
      {this.dot,
      this.right = false,
      this.filled = false,
      this.bare = false,
      this.size = 13,
      this.key,
      this.short,
      this.onTap,
      this.widthOf});

  /// The same item as plain text, without a border.
  _Item asBare() => _Item(id, text, color,
      dot: dot, right: right, filled: filled, bare: true, size: size, key: key, short: short, onTap: onTap, widthOf: widthOf);

  _Item withShort(_Item s) => _Item(id, text, color,
      dot: dot, right: right, filled: filled, bare: bare, size: size, key: key, short: s, onTap: onTap, widthOf: widthOf);

  _Item withTap(VoidCallback? tap) => _Item(id, text, color,
      dot: dot,
      right: right,
      filled: filled,
      bare: bare,
      size: size,
      key: key,
      short: short?.withTap(tap),
      onTap: tap,
      widthOf: widthOf);

  TextStyle get _style => bare
      ? AppTheme.mono(size, color: color, weight: FontWeight.w600)
      : AppTheme.display(size, color: filled ? AppTheme.activeButtonText : color, weight: FontWeight.w600, letterSpacing: 0.06);

  double _textWidth(String t) {
    final tp = TextPainter(text: TextSpan(text: t, style: _style), textDirection: TextDirection.ltr, maxLines: 1)..layout();
    final w = tp.width;
    tp.dispose();
    return w;
  }

  double get width {
    var w = _textWidth(text);
    if (widthOf != null) w = math.max(w, _textWidth(widthOf!));
    return w + (bare ? 4 : 22) + (dot != null ? 14 : 0);
  }

  Widget get pill {
    final label = Text(text, key: key, maxLines: 1, softWrap: false, style: _style);
    if (bare) return Padding(padding: const EdgeInsets.symmetric(horizontal: 2), child: label);
    final box = _box(label);
    if (widthOf != null) return SizedBox(width: width, child: box);
    if (id != 'mode') return box;
    // The presence chip: a 48 dp touch target around the 36 dp pill.
    return autoTip(
        AutoControl.presence.tip,
        GestureDetector(
          key: const ValueKey('auto-presence-chip'),
          behavior: HitTestBehavior.opaque,
          onTap: onTap,
          child: SizedBox(height: 48, child: Center(widthFactor: 1, child: box)),
        ));
  }

  Widget _box(Widget label) {
    return Container(
      height: 36,
      alignment: widthOf == null ? null : Alignment.center,
      padding: const EdgeInsets.symmetric(horizontal: 10),
      decoration: BoxDecoration(
        color: filled ? color : AppTheme.pane,
        border: Border.all(color: filled ? color : AppTheme.blend(color, 0.7)),
        borderRadius: BorderRadius.circular(4),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (dot != null) ...[
            Container(width: 9, height: 9, decoration: BoxDecoration(color: dot, shape: BoxShape.circle)),
            const SizedBox(width: 5),
          ],
          label,
        ],
      ),
    );
  }
}

/// One block that says what the station does now, for the phone: stopped
/// (with the way on), transmitting, or receiving. Nothing while the strip
/// shows a pill for offline, late or missing data, or a session that does
/// not run. Plain text only.
class AutoStatusBlock extends StatelessWidget {
  const AutoStatusBlock({super.key});

  @override
  Widget build(BuildContext context) {
    return AutoTicker(
      builder: (context, live) {
        final store = context.read<BusStore>();
        final view = store.autoOp;
        final status = store.slots[autoOpSlot]?.status;
        if (status != 'online' || live.data != AutoData.fresh || view?.session?.state != 'running') {
          return const SizedBox.shrink();
        }
        final late = live.age != null && live.age! >= const Duration(seconds: 3);
        if (late) return const SizedBox.shrink();
        final String head;
        final String? sub;
        final Color color;
        if (view?.latched == true) {
          final reason = view?.stopReason;
          head = 'Stopped';
          sub = '${reason == null || reason.isEmpty ? '' : '$reason. '}End the session, then start again.';
          color = AppTheme.red;
        } else if (view?.station?.transmitting == true) {
          head = 'Transmitting';
          sub = null;
          color = AppTheme.red;
        } else {
          head = 'Receiving';
          sub = null;
          color = AppTheme.txtMute;
        }
        return Container(
          key: const ValueKey('auto-status-block'),
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
          decoration: BoxDecoration(
            color: color == AppTheme.red ? AppTheme.blend(AppTheme.red, 0.14) : AppTheme.pane,
            border: Border.all(color: color == AppTheme.red ? AppTheme.red : AppTheme.cardLine),
            borderRadius: BorderRadius.circular(4),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(head,
                  key: const ValueKey('auto-status-head'),
                  style: AppTheme.display(16, color: color == AppTheme.red ? AppTheme.red : AppTheme.txt, weight: FontWeight.w700)),
              if (sub != null)
                Text(sub, maxLines: 2, overflow: TextOverflow.ellipsis, style: AppTheme.body(12, color: AppTheme.txtMute)),
            ],
          ),
        );
      },
    );
  }
}

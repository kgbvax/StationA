import 'package:flutter/material.dart';

import '../theme.dart';

/// One shape for every two-way switch on the HF page (PA operate/standby,
/// tuner in line/bypass): two segments side by side (or stacked, [vertical]), the live position in
/// the one selected style the console uses for a chosen normal state (accent
/// fill, `actionButton(active: true)`). Neither position is a warning, so
/// neither gets amber or red. [firstColor] and [secondColor] light a segment
/// in another color (the PA: operate green, standby orange).
///
/// [value] is true for [first], false for [second], null when the position
/// is unknown (no segment selected). A tap on the other segment calls
/// [onChanged]; a tap on the selected one does nothing. The segments follow
/// the bus, not the tap: they change when the device reports the new state.
///
/// Disabled ([onChanged] null) the switch shows no selected segment at all:
/// an offline device has no live position, and a lit segment would claim one.
class TwoWaySwitch extends StatelessWidget {
  final String first;
  final String second;
  final bool? value;
  final ValueChanged<bool>? onChanged;
  final String semanticsLabel;

  /// Stack the segments, [first] on top, where width is short (the PA
  /// switch beside its meters). The look and behaviour stay the same.
  final bool vertical;

  /// Fill and frame of the lit [first] / [second] segment. Null: the accent
  /// color.
  final Color? firstColor;
  final Color? secondColor;

  const TwoWaySwitch({
    super.key,
    required this.first,
    required this.second,
    required this.value,
    required this.onChanged,
    required this.semanticsLabel,
    this.vertical = false,
    this.firstColor,
    this.secondColor,
  });

  Color _litColor(bool isFirst) => (isFirst ? firstColor : secondColor) ?? AppTheme.accent;

  static const double height = 44;
  static const double _radius = 4;
  static const double _line = 1.4;

  @override
  Widget build(BuildContext context) {
    final enabled = onChanged != null;
    final shown = enabled ? value : null;
    return Semantics(
      container: true,
      label: semanticsLabel,
      enabled: enabled,
      child: Container(
        height: vertical ? null : height,
        // The frame is painted over the segments (_FramePainter), so it adds
        // no padding: the lit segment fills to the frame edge and the clip
        // gives it the same 4 px corners as an actionButton. The lit segment
        // also gets an accent frame, as a lit actionButton has.
        clipBehavior: Clip.antiAlias,
        decoration: BoxDecoration(
          color: AppTheme.pane,
          borderRadius: BorderRadius.circular(_radius),
        ),
        child: CustomPaint(
          foregroundPainter: _FramePainter(
            line: enabled ? AppTheme.cardLineHi : AppTheme.cardLine,
            accent: _litColor(shown ?? true),
            lit: shown,
            vertical: vertical,
          ),
          child: Flex(
            direction: vertical ? Axis.vertical : Axis.horizontal,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Expanded(child: _segment(first, true, shown == true, enabled)),
              // Space for the divider; _FramePainter draws it.
              SizedBox(
                width: vertical ? null : _line,
                height: vertical ? _line : null,
              ),
              Expanded(child: _segment(second, false, shown == false, enabled)),
            ],
          ),
        ),
      ),
    );
  }

  Widget _segment(String text, bool isFirst, bool selected, bool enabled) {
    final Color fg = selected
        ? AppTheme.activeButtonText
        : enabled
        ? AppTheme.txt
        : AppTheme.txtFaint;
    return Semantics(
      button: true,
      selected: selected,
      enabled: enabled,
      label: text,
      excludeSemantics: true,
      child: GestureDetector(
        behavior: HitTestBehavior.opaque,
        onTap: enabled && value != isFirst ? () => onChanged!(isFirst) : null,
        child: Container(
          key: ValueKey('$semanticsLabel-${isFirst ? 'first' : 'second'}'),
          color: selected ? _litColor(isFirst) : Colors.transparent,
          alignment: Alignment.center,
          padding: const EdgeInsets.symmetric(horizontal: 6),
          child: Text(
            text,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: AppTheme.mono(
              14,
              color: fg,
              // The actionButton text weight, lit or not.
              weight: FontWeight.w600,
            ),
          ),
        ),
      ),
    );
  }
}

/// The switch frame, the divider and, around the lit segment, an accent
/// frame instead of the grey one. Strokes are centred half a line inside the edge, as Border.all
/// draws them. The lit frame keeps the outer corners round and the corners
/// at the divider square.
class _FramePainter extends CustomPainter {
  final Color line;
  final Color accent;
  final bool? lit;
  final bool vertical;

  const _FramePainter({
    required this.line,
    required this.accent,
    required this.lit,
    required this.vertical,
  });

  @override
  void paint(Canvas canvas, Size size) {
    const w = TwoWaySwitch._line;
    const r = Radius.circular(TwoWaySwitch._radius - w / 2);
    final stroke = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = w;
    final outer = (Offset.zero & size).deflate(w / 2);
    final outerRRect = RRect.fromRectAndRadius(outer, r);
    final mid = vertical ? size.height / 2 : size.width / 2;
    if (lit == null) {
      canvas.drawRRect(outerRRect, stroke..color = line);
      final divider = vertical
          ? (Offset(outer.left, mid), Offset(outer.right, mid))
          : (Offset(mid, outer.top), Offset(mid, outer.bottom));
      canvas.drawLine(divider.$1, divider.$2, stroke..color = line);
      return;
    }
    final first = lit!;
    // The grey frame is drawn only beside the lit segment, clipped at the
    // far side of the divider stroke. A grey stroke under the accent stroke
    // would show as an anti-aliased grey edge around the lit segment.
    final bounds = Offset.zero & size;
    final unlitArea = vertical
        ? (first
              ? Rect.fromLTRB(0, mid + w / 2, size.width, size.height)
              : Rect.fromLTRB(0, 0, size.width, mid - w / 2))
        : (first
              ? Rect.fromLTRB(mid + w / 2, 0, size.width, size.height)
              : Rect.fromLTRB(0, 0, mid - w / 2, size.height));
    canvas.save();
    canvas.clipRect(unlitArea.intersect(bounds));
    canvas.drawRRect(outerRRect, stroke..color = line);
    canvas.restore();
    // The lit segment's frame edge at the divider runs on the divider's
    // centre line, so the accent stroke is the divider.
    final Rect seg;
    if (vertical) {
      seg = first
          ? Rect.fromLTRB(outer.left, outer.top, outer.right, mid)
          : Rect.fromLTRB(outer.left, mid, outer.right, outer.bottom);
    } else {
      seg = first
          ? Rect.fromLTRB(outer.left, outer.top, mid, outer.bottom)
          : Rect.fromLTRB(mid, outer.top, outer.right, outer.bottom);
    }
    // Round only the corners on the frame's outer edge.
    final top = !vertical || first;
    final bottom = !vertical || !first;
    final left = vertical || first;
    final right = vertical || !first;
    const z = Radius.zero;
    final rrect = RRect.fromRectAndCorners(
      seg,
      topLeft: top && left ? r : z,
      topRight: top && right ? r : z,
      bottomLeft: bottom && left ? r : z,
      bottomRight: bottom && right ? r : z,
    );
    canvas.drawRRect(rrect, stroke..color = accent);
  }

  @override
  bool shouldRepaint(_FramePainter old) =>
      old.line != line ||
      old.accent != accent ||
      old.lit != lit ||
      old.vertical != vertical;
}

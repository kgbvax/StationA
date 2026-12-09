import 'package:flutter/material.dart';

import '../theme.dart';

/// One shape for every two-way switch on the HF page (PA operate/standby,
/// tuner in line/bypass): two segments side by side (or stacked, [vertical]), the live position in
/// the one selected style the console uses for a chosen normal state (accent
/// fill, `actionButton(active: true)`). Neither position is a warning, so
/// neither gets amber or red.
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

  const TwoWaySwitch({
    super.key,
    required this.first,
    required this.second,
    required this.value,
    required this.onChanged,
    required this.semanticsLabel,
    this.vertical = false,
  });

  static const double height = 44;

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
        // The border is a foreground decoration, so it adds no padding: the
        // lit segment fills to the frame edge and the clip gives it the same
        // 4 px corners as an actionButton. A border in `decoration` would
        // inset the fill and leave square fill corners inside a round frame.
        clipBehavior: Clip.antiAlias,
        decoration: BoxDecoration(
          color: AppTheme.pane,
          borderRadius: BorderRadius.circular(4),
        ),
        foregroundDecoration: BoxDecoration(
          border: Border.all(color: enabled ? AppTheme.cardLineHi : AppTheme.cardLine, width: 1.4),
          borderRadius: BorderRadius.circular(4),
        ),
        child: Flex(
          direction: vertical ? Axis.vertical : Axis.horizontal,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Expanded(child: _segment(first, true, shown == true, enabled)),
            Container(
              width: vertical ? null : 1.4,
              height: vertical ? 1.4 : null,
              color: enabled ? AppTheme.cardLineHi : AppTheme.cardLine,
            ),
            Expanded(child: _segment(second, false, shown == false, enabled)),
          ],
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
          color: selected ? AppTheme.accent : Colors.transparent,
          alignment: Alignment.center,
          padding: const EdgeInsets.symmetric(horizontal: 6),
          child: Text(
            text,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: AppTheme.mono(14, color: fg, weight: selected ? FontWeight.w700 : FontWeight.w500),
          ),
        ),
      ),
    );
  }
}

import 'package:flutter/material.dart';

import '../../store/bus_store.dart';
import '../theme.dart';

/// The device name from the slot's `/meta` HA-discovery block
/// (`expose.device.name`), else [fallback]. The station convention: the
/// device name lives on the bus, not in the UI.
String deviceName(BusStore store, String slot, String fallback) {
  final expose = store.slots[slot]?.meta?['expose'];
  if (expose is! Map) return fallback;
  final dev = expose['device'];
  if (dev is! Map) return fallback;
  final name = dev['name'];
  return name is String && name.isNotEmpty ? name : fallback;
}

/// Sentence case for a device-reported text such as `HOT SWITCHING ATTEMPT`
/// or `high swr`: the first letter up, the rest down, with the few
/// abbreviations the station uses kept in capitals.
String sentenceCase(String s) {
  const keep = {'swr', 'pa', 'alc', 'atu', 'rf', 'tx', 'rx', 'ac', 'dc', 'cpu'};
  final words = s.trim().toLowerCase().split(RegExp(r'\s+'));
  final out = [
    for (final w in words) keep.contains(w) ? w.toUpperCase() : w,
  ].join(' ');
  if (out.isEmpty) return out;
  return out[0].toUpperCase() + out.substring(1);
}

/// The card header's right side: the device name in plain muted text. No
/// pill and no state word: the panel's controls show the state.
class DeviceNameLabel extends StatelessWidget {
  final String name;
  const DeviceNameLabel(this.name, {super.key});

  @override
  Widget build(BuildContext context) =>
      Text(name, style: AppTheme.mono(12, color: AppTheme.txtMute, weight: FontWeight.w500));
}

/// One plain sentence in the card header, in place of the device name, for
/// a state the controls cannot show (offline, a fault, a warning). Normal
/// states get no sentence. It sits in the header row so a status never
/// makes the card taller; a long one is cut with an ellipsis (the fault
/// list holds the full text). Pass it as [CardHeader.trailing].
class PanelStatusLine extends StatelessWidget {
  final String text;
  final Color color;
  const PanelStatusLine(this.text, {super.key, required this.color});

  @override
  Widget build(BuildContext context) => Flexible(
        child: Padding(
          padding: const EdgeInsets.only(left: 12),
          child: Text(
            text,
            key: const ValueKey('panel-status-line'),
            textAlign: TextAlign.right,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: AppTheme.body(13, color: color, weight: FontWeight.w600),
          ),
        ),
      );
}

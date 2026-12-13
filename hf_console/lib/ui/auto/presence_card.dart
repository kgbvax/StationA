/// The presence card of the 75AUTO page on a phone in portrait: the mode
/// of 75auto, the time of operator presence that is left, and a large
/// RENEW PRESENCE button.
///
/// In auto mode 75auto halts when the presence time ends. A tap on RENEW
/// PRESENCE sends `touch`, as the presence chip of the status strip does,
/// under the same gate as the other commands of the page. In observe and
/// confirm mode the presence time does not apply: the card shows the mode
/// and no button.
///
/// The countdown moves only while the data is fresh. It is accent above
/// 5 min, amber at 5 min and below, red at 1 min and below, and HALT ARMED
/// at 0.
library;

import 'package:clock/clock.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:provider/provider.dart';

import '../../store/auto_op.dart';
import '../../store/bus_store.dart';
import '../theme.dart';
import 'auto_card.dart';
import 'auto_commands.dart';
import 'auto_live.dart';
import 'auto_tips.dart';

/// At this time left and below the countdown is amber.
const presenceWarnLeft = Duration(minutes: 5);

/// At this time left and below the countdown is red.
const presenceAlarmLeft = Duration(minutes: 1);

/// The height of RENEW PRESENCE.
const presenceButtonHeight = 60.0;

/// The presence time that is left at [live], in ms. Null without a mode
/// auto, an end time, or a time of the view. Zero or less: the time ended.
int? presenceLeftMs(AutoOpView? view, AutoLive live) {
  if (view?.session?.mode != 'auto') return null;
  final end = view?.presenceEndMs;
  final now = live.nowMs;
  if (end == null || end <= 0 || now == null) return null;
  return end - now;
}

/// [ms] as `mm:ss`, rounded up to the next second.
String presenceMmss(int ms) {
  final s = (ms + 999) ~/ 1000;
  return '${(s ~/ 60).toString().padLeft(2, '0')}:${(s % 60).toString().padLeft(2, '0')}';
}

/// The color of the countdown for [leftMs] at [live].
Color presenceColor(int leftMs, AutoLive live) {
  if (!live.live) return AppTheme.txtFaint;
  if (leftMs <= presenceAlarmLeft.inMilliseconds) return AppTheme.red;
  if (leftMs <= presenceWarnLeft.inMilliseconds) return AppTheme.amber;
  return AppTheme.accent;
}

class PresenceCard extends StatelessWidget {
  /// A lower row with smaller text and no title, for the phone. The title
  /// strip still shows the result of the last touch.
  final bool compact;

  const PresenceCard({super.key, this.compact = false});

  @override
  Widget build(BuildContext context) {
    final cmd = context.watch<AutoCommander>();
    return AutoTicker(
      builder: (context, live) {
        final store = context.read<BusStore>();
        final view = store.autoOp;
        final mode = view?.session?.mode;
        final gate = autoGateOf(store, live, keyStored: cmd.keyStored);
        final on = gate.operate == null;
        final line = cmd.operateLine(gate, clock.now());
        // The line of the card: the reason of the gate, or the result of the
        // last touch. Results of other commands show at their controls.
        final feedback = line == null || (line.control != null && line.control != AutoControl.presence) ? null : line;

        if (mode != 'auto') {
          final text = switch (mode) {
            'observe' => 'OBSERVE',
            'confirm' => 'CONFIRM',
            _ => '?',
          };
          return AutoCard(
            key: const ValueKey('auto-presence-card'),
            title: 'Mode',
            shrink: true,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
              child: Text(
                mode == null ? 'MODE ?' : '$text · no presence time',
                key: const ValueKey('auto-presence-mode'),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: AppTheme.display(
                  17,
                  color: mode == null ? AppTheme.txtMute : AppTheme.accent,
                  weight: FontWeight.w700,
                ),
              ),
            ),
          );
        }

        final left = presenceLeftMs(view, live);
        final String value;
        final Color color;
        if (left == null) {
          value = '?';
          color = AppTheme.txtMute;
        } else if (left <= 0) {
          value = 'HALT ARMED';
          color = live.live ? AppTheme.red : AppTheme.txtFaint;
        } else {
          value = presenceMmss(left);
          color = presenceColor(left, live);
        }

        return AutoCard(
          key: const ValueKey('auto-presence-card'),
          title: compact ? '' : 'Auto · presence',
          shrink: true,
          trailing: feedback == null
              ? null
              : FittedBox(
                  fit: BoxFit.scaleDown,
                  alignment: Alignment.centerRight,
                  child: Text(
                    feedback.text,
                    key: const ValueKey('auto-presence-line'),
                    maxLines: 1,
                    style: AppTheme.mono(10, color: feedback.color, weight: FontWeight.w600),
                  ),
                ),
          child: Padding(
            padding: const EdgeInsets.all(4),
            child: SizedBox(
              height: compact ? 48 : presenceButtonHeight,
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Expanded(
                    flex: 2,
                    child: Center(
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          if (compact) Text('Presence left', style: AppTheme.body(11, color: AppTheme.txtMute)),
                          FittedBox(
                            fit: BoxFit.scaleDown,
                            child: Text(
                              value,
                              key: const ValueKey('auto-presence-left'),
                              maxLines: 1,
                              style: AppTheme.mono(compact ? 22 : 34, color: color, weight: FontWeight.w700).copyWith(height: 1.0),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                  const SizedBox(width: 4),
                  Expanded(
                    flex: 3,
                    child: autoTip(
                      AutoControl.presence.tip,
                      ElevatedButton(
                        key: const ValueKey('auto-renew-presence'),
                        onPressed: on
                            ? () {
                                HapticFeedback.lightImpact();
                                cmd.send(AutoControl.presence, null);
                              }
                            : null,
                        style: AppTheme.actionButton().copyWith(
                          minimumSize: WidgetStatePropertyAll(Size(48, compact ? 48 : presenceButtonHeight)),
                          padding: const WidgetStatePropertyAll(EdgeInsets.symmetric(horizontal: 6)),
                          side: WidgetStatePropertyAll(
                            BorderSide(
                              width: 1.4,
                              color: feedback?.problem == true
                                  ? AppTheme.amber
                                  : (on ? AppTheme.accent : AppTheme.cardLine),
                            ),
                          ),
                          backgroundColor: WidgetStatePropertyAll(on ? AppTheme.accentDim : AppTheme.pane),
                        ),
                        child: FittedBox(
                          fit: BoxFit.scaleDown,
                          child: Text(
                            compact ? 'Renew' : 'RENEW PRESENCE',
                            style: AppTheme.display(
                              compact ? 14 : 17,
                              color: on ? AppTheme.blend(AppTheme.accent, 0.9) : AppTheme.txtFaint,
                              weight: FontWeight.w700,
                              letterSpacing: 0.06,
                            ),
                          ),
                        ),
                      ),
                    ),
                  ),
                ],
              ),
            ),
          ),
        );
      },
    );
  }
}

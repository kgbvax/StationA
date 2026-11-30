import 'package:flutter/material.dart';
import 'package:provider/provider.dart';
import '../../store/bus_store.dart';
import '../../mqtt/mqtt_service.dart';
import '../../store/wiring.dart';
import '../theme.dart';
import 'pulsing_amber_button.dart';
import 'status_pill.dart';

class AntennaPanel extends StatelessWidget {
  const AntennaPanel({super.key});

  static const _ports = ['off', 'port1', 'port3', 'port4', 'port6'];

  @override
  Widget build(BuildContext context) {
    final store = context.watch<BusStore>();
    final mqtt = context.read<MqttService>();

    final switchSlot = store.slots['muehle/hf/ant-switch'];
    final switchOnline = (switchSlot?.isOnline ?? false) && store.linkUp;
    // No state (or a state without 'selected') must not masquerade as a
    // port — least of all 'off', which would paint a dead bridge as a
    // deliberate grounded-safety state. It renders as Unknown instead.
    final selectedRaw = store.stateValueAs<String>('muehle/hf/ant-switch', 'selected');
    final selected = selectedRaw ?? '?';
    final settled = store.stateValueAs<bool>('muehle/hf/ant-switch', 'settled') ?? false;

    final selectSlot = store.slots['muehle/hf/antenna-select'];
    final selectOnline = (selectSlot?.isOnline ?? false) && store.linkUp;
    // Cold-switch guard (model §6): a port moves only with RF inhibited AND
    // RX *confirmed* — unknown radio state must block, not allow. RF is
    // reported on three independent paths — the radio's tx bit, its tune
    // carrier, and the PA's own keyed telemetry — and the switch may only
    // move when the radio link is up and all of them say rx/idle. The
    // reconciler path is exempt: with antenna-select online it arbitrates
    // the RF-inhibit ordering itself.
    final radioSlot = store.slots['muehle/hf/radio'];
    final radioOnline = store.linkUp && (radioSlot?.isOnline ?? false) &&
        (store.stateValueAs<bool>('muehle/hf/radio', 'device_online') ?? true);
    final radioTx = store.stateValueAs<String>('muehle/hf/radio', 'tx');
    final radioTuning = store.stateValueAs<bool>('muehle/hf/radio', 'tuning');
    final paKeyed = store.stateValueAs<String>('muehle/hf/pa', 'keyed');
    final rfSafe = radioOnline && radioTx == 'rx' && radioTuning != true && paKeyed != 'tx';
    final rfOn = store.rfState != RfState.rx;
    // No fabricated 'auto': with the reconciler offline or absent (it may not
    // even be deployed), the operator drives the switch directly and the
    // header must say so instead of asserting a policy nobody enforces.
    final mode = store.stateValueAs<String>('muehle/hf/antenna-select', 'mode');
    final managed = selectOnline && mode != null;

    final isManual = mode == 'manual';

    // Antenna-mode lock (storm / maintenance): antennaselect holds the
    // switch at GND above every other tier, manual hold included. The port
    // keys are off — a direct ant-switch publish in manual would bypass the
    // reconciler, and the switch firmware does not know the lock. AUTO /
    // MANUAL stay live: they only take effect once the lock is gone.
    final antMode = store.antMode;
    final locked = antMode.locked;

    // 'off' = all antenna ports grounded: nothing is connected to the TX
    // path, so operating is impossible — the label must shout that in red.
    // Only a confirmed state may claim it; unknown must not.
    final grounded = selectedRaw == 'off';

    void selectPort(String port) {
      if (!switchOnline || locked) return;
      // In manual mode the operator drives the switch directly. In auto mode,
      // send a request to antenna-select if it is online; otherwise fall back
      // to driving the switch directly.
      final direct = isManual || !selectOnline;
      if (direct && !rfSafe) return; // hot-switch guard: fail closed
      if (isManual) {
        mqtt.publish(
          cmdTopic('hf/ant-switch'),
          antennaSwitchPayload(port),
          retain: cmdRetain['muehle/hf/ant-switch']!,
        );
      } else if (selectOnline) {
        mqtt.publish(
          cmdTopic('hf/antenna-select'),
          antennaSelectPayload(port),
          retain: cmdRetain['muehle/hf/antenna-select']!,
        );
      } else {
        mqtt.publish(
          cmdTopic('hf/ant-switch'),
          antennaSwitchPayload(port),
          retain: cmdRetain['muehle/hf/ant-switch']!,
        );
      }
    }

    // Per-band antenna choice (antennaselect `band_choice`): present only
    // while the current band has more than one antenna. Auto mode only — in
    // manual the operator picks the port directly.
    final choice = _BandChoice.parse(store.stateValueAs<Map>('muehle/hf/antenna-select', 'band_choice'));
    final showChoice = choice != null && mode == 'auto';
    final choiceEnabled = selectOnline && !locked;

    void choose(String port) {
      if (!choiceEnabled || choice == null) return;
      // One-shot: antennaselect persists the choice itself, so a retained
      // copy must never sit on the topic that carries the auto/manual mode.
      mqtt.publish(cmdTopic('hf/antenna-select'), antennaChoosePayload(choice.band, port), retain: false);
    }

    void setMode(String newMode) {
      if (!selectOnline) return;
      mqtt.publish(
        cmdTopic('hf/antenna-select'),
        antennaSelectPayload(newMode),
        retain: cmdRetain['muehle/hf/antenna-select']!,
      );
    }

    final (suffix, suffixColor) = rfOn
        ? ('RF ON', AppTheme.red)
        : !settled
            ? ('NO RF', AppTheme.amber)
            : ('', null);

    // The card is the outer Container so it always fills the layout width;
    // the pill floats over its top padding band. (A Stack whose children
    // are all Positioned cannot size itself inside a scroll view.)
    return Container(
      decoration: BoxDecoration(
        color: AppTheme.card,
        border: Border(top: BorderSide(color: AppTheme.cardLine)),
      ),
      child: Stack(
        children: [
          Padding(
            // Top padding clears the corner-overlaid status pill.
            padding: const EdgeInsets.fromLTRB(12, 26, 12, 10),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    ..._ports.map((port) {
                      final label = antennaMap[port] ?? port;
                      final isActive = port == selected;
                      final direct = isManual || !selectOnline;
                      return ElevatedButton(
                        // Exactly selectPort's guard: direct-drive moves the port
                        // only with RF inhibited and RX confirmed (fail closed).
                        onPressed: switchOnline && !locked && (!direct || rfSafe) ? () => selectPort(port) : null,
                        // Grounded is the one selection that prevents operation,
                        // so even while active it renders in solid red, not accent.
                        style: AppTheme.actionButton(
                          dangerActive: isActive && grounded,
                          active: isActive && !grounded,
                        ),
                        child: Text(label.toUpperCase()),
                      );
                    }),
                    const SizedBox(width: 20),
                    ElevatedButton(
                      onPressed: selectOnline ? () => setMode('auto') : null,
                      style: AppTheme.actionButton(active: managed && mode == 'auto'),
                      child: const Text('AUTO'),
                    ),
                    // Manual routing overrides the reconciler — amber pulse while
                    // engaged: an operator hold, not a fault (unlike the grounded
                    // port buttons, which stay red).
                    PulsingAmberButton(
                      onPressed: selectOnline ? () => setMode('manual') : null,
                      engaged: isManual,
                      child: const Text('MANUAL'),
                    ),
                  ],
                ),
                if (showChoice) ...[
                  const SizedBox(height: 8),
                  Wrap(
                    key: const ValueKey('antenna-band-choice'),
                    spacing: 8,
                    runSpacing: 8,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      SizedBox(
                        width: 44,
                        child: Text(
                          choice.band.toUpperCase(),
                          style: AppTheme.mono(12, color: AppTheme.txtMute, weight: FontWeight.w700),
                        ),
                      ),
                      ...choice.options.map((port) => ElevatedButton(
                            onPressed: choiceEnabled ? () => choose(port) : null,
                            style: AppTheme.actionButton(active: port == choice.selected),
                            child: Text((antennaMap[port] ?? port).toUpperCase()),
                          )),
                    ],
                  ),
                ],
              ],
            ),
          ),
          if (locked)
            Positioned(
              top: 8,
              left: 12,
              right: 150,
              child: Text(
                // Only a confirmed 'off' may claim grounded (see above):
                // antennaselect may be down, or holding while RF is on.
                '${antMode.label} LOCK · ${grounded ? 'grounded' : 'grounding…'}',
                key: const ValueKey('antenna-lock-reason'),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: AppTheme.mono(11, color: AppTheme.amber, weight: FontWeight.w700),
              ),
            ),
          // The pill paints last so it sits on top of the card.
          Positioned(
            top: 6,
            right: 10,
            child: StatusPill(
              slots: const ['muehle/hf/ant-switch', 'muehle/hf/antenna-select'],
              label: 'Ant switch',
              useMetaName: false,
              suffix: suffix.isEmpty ? null : suffix,
              suffixColor: suffixColor,
              stickySuffix: true, // RF ON is true regardless of the switch link
            ),
          ),
        ],
      ),
    );
  }
}

/// antenna-select `/state.band_choice`: the current band's antenna options
/// and the one in use. Null unless it is a map with a band and options.
class _BandChoice {
  final String band;
  final List<String> options;
  final String? selected;
  const _BandChoice(this.band, this.options, this.selected);

  static _BandChoice? parse(Map? m) {
    if (m == null) return null;
    final band = m['band'];
    final opts = m['options'];
    if (band is! String || band.isEmpty || opts is! List) return null;
    final options = opts.whereType<String>().toList();
    if (options.isEmpty) return null;
    final sel = m['selected'];
    return _BandChoice(band, options, sel is String ? sel : null);
  }
}

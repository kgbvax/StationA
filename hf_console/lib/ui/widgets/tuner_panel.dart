import 'package:flutter/material.dart';
import 'package:provider/provider.dart';
import '../../store/bus_store.dart';
import '../../mqtt/mqtt_service.dart';
import '../../store/wiring.dart';
import '../theme.dart';
import 'card_container.dart';
import 'panel_status.dart';
import 'two_way_switch.dart';

class TunerPanel extends StatelessWidget {
  const TunerPanel({super.key});

  @override
  Widget build(BuildContext context) {
    final store = context.watch<BusStore>();
    final mqtt = context.read<MqttService>();

    final slot = store.slots['muehle/hf/tuner'];
    final online = (slot?.isOnline ?? false) && store.linkUp;
    final inline = store.stateValueAs<bool>('muehle/hf/tuner', 'inline') ?? false;
    // STANDBY disconnects all antennas: no RF path at all, worse than bypass.
    // A bridge that does not report `operate` counts as operating.
    final standby = store.stateValueAs<bool>('muehle/hf/tuner', 'operate') == false;
    final settling = store.stateValueAs<bool>('muehle/hf/tuner', 'settling') ?? false;
    final fault = store.stateValueAs<String>('muehle/hf/tuner', 'fault') ?? '';
    // Set by the bridge for a few seconds after it refused a tune (PA enabled).
    final refused = store.stateValueAs<String>('muehle/hf/tuner', 'tune_refused') ?? '';
    final swr = store.stateValueAs<num>('muehle/hf/tuner', 'swr')?.toDouble() ?? 1.0;

    final name = deviceName(store, 'muehle/hf/tuner', 'TGXL');
    final status = _statusLine(online, name, standby, fault, swr, refused);

    void setInline(bool value) {
      if (!online) return;
      mqtt.publish(
        cmdTopic('hf/tuner'),
        tunerInlinePayload(value),
        retain: cmdRetain['muehle/hf/tuner']!,
      );
    }

    void tune() {
      // A second tune queued against a settling tuner just competes with the
      // in-flight one — hold taps while it works.
      if (!online || settling) return;
      mqtt.publish(
        cmdTopic('hf/tuner'),
        tunerTunePayload('auto'),
        retain: cmdRetain['muehle/hf/tuner']!,
      );
    }

    return CardContainer(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          CardHeader(
            title: 'Tuner',
            trailing: status != null ? PanelStatusLine(status.$1, color: status.$2) : DeviceNameLabel(name),
          ),
          const SizedBox(height: 10),
          Row(
            children: [
              // In line / bypass is the tuner's two-way switch, the same
              // shape as the PA's operate / standby. In standby (antennas
              // disconnected) neither position is lit; "In line" leaves
              // standby first (bridge: operate set=1, then bypass set=0).
              // antennaselect's tuner follow sends on a band or antenna
              // change and re-sends only within 2 min of that, so a later
              // press here stands.
              Expanded(
                flex: 2,
                child: TwoWaySwitch(
                  key: const ValueKey('tuner-inline-switch'),
                  first: 'In line',
                  second: 'Bypass',
                  semanticsLabel: 'Tuner path',
                  value: standby ? null : inline,
                  onChanged: online ? setInline : null,
                ),
              ),
              const SizedBox(width: 8),
              // Pinned to the switch height: desktop visual density would
              // make the button 36 px high beside the 44 px switch.
              Expanded(child: SizedBox(
                height: TwoWaySwitch.height,
                child: ElevatedButton(
                  onPressed: online && !settling ? tune : null,
                  style: AppTheme.actionButton(),
                  child: Text(settling ? 'Tuning…' : 'Tune'),
                ),
              )),
            ],
          ),
        ],
      ),
    );
  }

  /// The one status sentence, for what the switch and the Tune key cannot
  /// show. In line and bypass are chosen normal states and get no line;
  /// tuning shows on the key.
  (String, Color)? _statusLine(bool online, String name, bool standby, String fault, double swr, String refused) {
    final faultText = fault.isNotEmpty ? 'Fault: ${sentenceCase(fault)}.' : null;
    if (!online) return ('$name is offline.${faultText != null ? ' Last $faultText' : ''}', AppTheme.red);
    if (faultText != null) return (faultText, AppTheme.red);
    if (refused.isNotEmpty) return ('Tune refused: $refused.', AppTheme.red);
    if (standby) return ('Tuner in standby: all antennas are disconnected.', AppTheme.red);
    if (swr >= 2.0) return ('High SWR: ${swr.toStringAsFixed(swr < 10 ? 1 : 0)}.', _swrColor(swr));
    return null;
  }

  /// SWR thresholds on the inline suffix — 3.5:1 and 1.1:1 must not read alike.
  Color _swrColor(double swr) {
    if (swr >= 3.0) return AppTheme.red;
    return AppTheme.amber;
  }
}

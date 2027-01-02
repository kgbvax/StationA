import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/bus_store.dart';
import 'package:hf_console/ui/widgets/pa_panel.dart';
import 'package:hf_console/ui/theme.dart';
import '../../support/fake_mqtt_service.dart';
import '../../support/fixtures.dart';
import '../../support/test_harness.dart';

void main() {
  final statusLine = find.byKey(const ValueKey('panel-status-line'));
  String statusText(WidgetTester t) => t.widget<Text>(statusLine).data!;
  Finder segment(String which) => find.byKey(ValueKey('PA mode-$which'));
  Color segmentFill(WidgetTester t, String which) => (t.widget<Container>(segment(which)).color) ?? Colors.transparent;

  group('PaPanel', () {
    testWidgets('offline: one plain sentence, greyed meters, no selected mode', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'OM2000A+ is offline.');
      expect(tester.widget<Text>(statusLine).style!.color, AppTheme.red);
      // No pill, no all-caps state words.
      expect(find.textContaining('OFFLINE'), findsNothing);
      expect(find.textContaining('·'), findsNothing);
      // One two-way switch, neither position lit.
      expect(find.byKey(const ValueKey('pa-mode-switch')), findsOneWidget);
      expect(segmentFill(tester, 'first'), Colors.transparent);
      expect(segmentFill(tester, 'second'), Colors.transparent);
      // Meters show no value.
      expect(find.text('0.0 W'), findsNothing);
    });

    testWidgets('offline keeps the last stale standby unlit', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy();
      store.applyState('muehle/hf/pa', {'mode': 'standby', 'device_online': false});
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'OM2000A+ is offline.');
      expect(segmentFill(tester, 'second'), Colors.transparent);
    });

    testWidgets('healthy: device name in the header, no status line', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy();

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      expect(find.text('OM2000A+'), findsOneWidget);
      expect(statusLine, findsNothing);
      expect(find.text('Operate'), findsOneWidget);
      expect(find.text('Standby'), findsOneWidget);
    });

    testWidgets('operate lights green, standby orange', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy(); // operate

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();
      expect(segmentFill(tester, 'first'), AppTheme.green);
      expect(segmentFill(tester, 'second'), Colors.transparent);

      store.applyState('muehle/hf/pa', {'mode': 'standby'});
      await tester.pumpAndSettle();
      // Standby is the chosen safe state, not a warning: orange, not amber.
      expect(segmentFill(tester, 'first'), Colors.transparent);
      expect(segmentFill(tester, 'second'), AppTheme.orange);
    });

    testWidgets('a PA error shows as a sentence-case fault line', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaFault(error: 'HOT SWITCHING ATTEMPT');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'Fault: Hot switching attempt.');
      expect(tester.widget<Text>(statusLine).style!.color, AppTheme.red);
    });

    testWidgets('a tap on Operate in standby publishes set_mode operate', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy();
      store.applyState('muehle/hf/pa', {'mode': 'standby', 'keyed': 'rx', 'fault': 'none', 'power': 'on', 'device_online': true});

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(find.text('Operate'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.topic, 'muehle/hf/pa/cmd');
      expect(mqtt.publishes.first.payload, contains('set_mode'));
      expect(mqtt.publishes.first.payload, contains('operate'));
      expect(mqtt.publishes.first.retain, isFalse);
    });

    testWidgets('a tap on Standby in operate publishes set_mode standby; on Operate nothing', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy(); // mode operate

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(find.text('Operate'));
      await tester.pumpAndSettle();
      expect(mqtt.publishes, isEmpty);

      await tester.tap(find.text('Standby'));
      await tester.pumpAndSettle();
      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.payload, contains('standby'));
    });

    testWidgets('does not publish when offline', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(find.text('Operate'), warnIfMissed: false);
      await tester.tap(find.text('Standby'), warnIfMissed: false);
      await tester.pumpAndSettle();

      expect(mqtt.publishes, isEmpty);
    });

    testWidgets('never shows reflected-power readout', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaTransmitting(fwd: 800, rfl: 20);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      // Reflected power is not displayed at all — neither while transmitting…
      expect(find.textContaining('REFL'), findsNothing);

      // …nor while receiving.
      store.applyState('muehle/hf/pa', {
        'mode': 'operate',
        'keyed': 'rx',
        'fault': 'none',
        'error': '',
        'temp_c': 38.5,
        'fwd_power_w': 0,
        'rfl_power_w': 20,
        'swr': 1.1,
        'pa_state': 'OPR/RX',
        'power': 'on',
        'device_online': true,
        'ts': '2026-08-20T14:30:00.000000',
      });
      // pump, not pumpAndSettle: the peak-hold decay timer is still running.
      await tester.pump();

      expect(find.textContaining('REFL'), findsNothing);
    });

    testWidgets('draws one held peak marker per meter', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaTransmitting(fwd: 800, rfl: 20);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pump();

      // One peak triangle above each bar; the old percentile marker is gone.
      expect(find.byKey(const ValueKey('pa-fwd-peak')), findsOneWidget);
      expect(find.byKey(const ValueKey('pa-swr-peak')), findsOneWidget);
      expect(find.byKey(const ValueKey('pa-fwd-p95')), findsNothing);
    });

    testWidgets('warm-up, cool-down and off are named and light neither mode', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy();
      // The PLC relay plays no part: the PA can be on while it is off.
      store.applyState('muehle/hf/switch', {'pa': 'off', 'trx': 'on', 'device_online': true});
      Map<String, dynamic> state(String paState, String power, [Map<String, dynamic> more = const {}]) => {
        'mode': 'standby', 'keyed': 'inhibited', 'fault': 'none', 'swr': 0, 'pa_state': paState, 'power': power,
        'device_online': true, ...more,
      };
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      for (final (st, line) in [
        (state('WARMUP', 'on', {'warmup_s': 149}), 'PA is warming up, 2:29 left.'),
        (state('COOLDOWN', 'on'), 'PA is cooling down.'),
        (state('OFF', 'off'), 'PA is switched off.'),
      ]) {
        store.applyState('muehle/hf/pa', st);
        await tester.pumpAndSettle();
        expect(statusText(tester), line);
        expect(tester.widget<Text>(find.byKey(const ValueKey('pa-meter-value-SWR'))).textSpan!.toPlainText(), '1.0');
        expect(segmentFill(tester, 'first'), Colors.transparent, reason: line);
        expect(segmentFill(tester, 'second'), Colors.transparent, reason: line);
      }
      // Standby itself is normal: lit segment, no status line.
      store.applyState('muehle/hf/pa', state('STANDBY', 'on'));
      await tester.pumpAndSettle();
      expect(statusLine, findsNothing);
      expect(segmentFill(tester, 'second'), AppTheme.orange);
    });

    testWidgets('power key: on at once, off after a confirmation, none while transmitting', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy();
      final key = find.byKey(const ValueKey('pa-power'));
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();
      expect(key, findsNothing, reason: 'the bridge does not advertise set_power');

      store.applyMeta('muehle/hf/pa', {
        'expose': {
          'fields': [
            {'key': 'power', 'writable': true},
          ],
        },
      });
      await tester.pumpAndSettle();
      await tester.tap(key);
      await tester.pumpAndSettle();
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(mqtt.publishes, isEmpty);
      await tester.tap(key);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('pa-off-confirm')));
      await tester.pumpAndSettle();
      expect(mqtt.publishes.single.payload, allOf(contains('set_power'), contains('off')));
      expect(mqtt.publishes.single.retain, isFalse);

      store.applyState('muehle/hf/pa', {'power': 'off', 'pa_state': 'OFF', 'keyed': 'inhibited', 'device_online': true});
      await tester.pumpAndSettle();
      await tester.tap(key);
      await tester.pumpAndSettle();
      expect(mqtt.publishes.last.payload, allOf(contains('set_power'), contains('on')));

      store.setPaTransmitting();
      await tester.pump();
      await tester.tap(key, warnIfMissed: false);
      await tester.pump();
      expect(mqtt.publishes.length, 2);
    });

    testWidgets('bar releases and peak marker holds, then decays slowly', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaTransmitting(fwd: 800, rfl: 20);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pump();

      final peak = find.byKey(const ValueKey('pa-fwd-peak'));
      double peakX() => tester.getTopLeft(peak).dx;
      final atPeak = peakX();

      // Unkey: live power drops to zero.
      store.applyState('muehle/hf/pa', _rx);
      await tester.pump();

      // The readout (and bar) release instead of snapping to zero.
      expect(find.text('0.0 W'), findsNothing);

      // Held at the peak for 2 s…
      await tester.pump(const Duration(milliseconds: 1500));
      expect(peakX(), atPeak);
      // …by then the bar has released to zero.
      await tester.pump(const Duration(milliseconds: 1500));
      expect(find.text('0.0 W'), findsOneWidget);

      // …then drains slowly (2000 W / 10 s): partway down at 4 s.
      await tester.pump(const Duration(seconds: 1));
      final mid = peakX();
      expect(mid, lessThan(atPeak));

      // 800 W is gone by ~6 s; at zero the marker parks at the origin
      // instead of disappearing — removing it would jump the layout.
      await tester.pump(const Duration(seconds: 6));
      expect(peakX(), lessThan(mid));
      expect(peak, findsOneWidget);
      // Stack keeps its height at zero: compact bar 8 + one 7 px marker row + 1 px gap.
      final stackSize = tester.getSize(find.byKey(const ValueKey('pa-meter-stack')).first);
      expect(stackSize.height, 8.0 + 7.0 + 1.0);
    });

    testWidgets('peak marker drains one even step per frame (no stutter)', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaTransmitting(fwd: 1000, rfl: 20);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pump();
      store.applyState('muehle/hf/pa', _rx);
      await tester.pump();
      // Past the 2 s hold and the bar's release: only the linear drain moves.
      await tester.pump(const Duration(milliseconds: 2500));

      final peak = find.byKey(const ValueKey('pa-fwd-peak'));
      final xs = <double>[];
      for (var i = 0; i < 12; i++) {
        await tester.pump(const Duration(milliseconds: 16));
        xs.add(tester.getTopLeft(peak).dx);
      }
      // Every 16 ms frame moves the marker, and by the same amount: the old
      // 33 ms Timer moved it only on some frames, in uneven jumps.
      final steps = [for (var i = 1; i < xs.length; i++) xs[i - 1] - xs[i]];
      for (final s in steps) {
        expect(s, greaterThan(0));
        expect(s, closeTo(steps.first, 1e-6));
      }
    });

    testWidgets('bar and peak rise instantly', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaTransmitting(fwd: 200, rfl: 5);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pump();
      final low = tester.getTopLeft(find.byKey(const ValueKey('pa-fwd-peak'))).dx;

      store.applyState('muehle/hf/pa', {'fwd_power_w': 800});
      await tester.pump();

      expect(find.text('800 W'), findsOneWidget);
      expect(tester.getTopLeft(find.byKey(const ValueKey('pa-fwd-peak'))).dx, greaterThan(low));
    });
  });
}

const _rx = {
  'mode': 'operate',
  'keyed': 'rx',
  'fault': 'none',
  'error': '',
  'temp_c': 38.5,
  'fwd_power_w': 0,
  'rfl_power_w': 20,
  'swr': 1.1,
  'pa_state': 'OPR/RX',
  'power': 'on',
  'device_online': true,
  'ts': '2026-08-20T14:30:00.000000',
};

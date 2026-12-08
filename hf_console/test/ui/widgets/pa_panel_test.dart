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

      expect(statusText(tester), 'ACOM 1200S is offline.');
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

      expect(statusText(tester), 'ACOM 1200S is offline.');
      expect(segmentFill(tester, 'second'), Colors.transparent);
    });

    testWidgets('healthy: device name in the header, no status line', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy();

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      expect(find.text('ACOM 1200S'), findsOneWidget);
      expect(statusLine, findsNothing);
      expect(find.text('Operate'), findsOneWidget);
      expect(find.text('Standby'), findsOneWidget);
    });

    testWidgets('operate and standby share one neutral selected style', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy(); // operate

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();
      expect(segmentFill(tester, 'first'), AppTheme.accent);
      expect(segmentFill(tester, 'second'), Colors.transparent);

      store.applyState('muehle/hf/pa', {'mode': 'standby'});
      await tester.pumpAndSettle();
      // Standby is the chosen safe state, not a warning: no amber.
      expect(segmentFill(tester, 'first'), Colors.transparent);
      expect(segmentFill(tester, 'second'), AppTheme.accent);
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

    testWidgets('shows the relay-off line when the remote-on relay is open', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy();
      // Relay off: hf/switch has the PA relay de-energized.
      store.applyState('muehle/hf/switch', {'pa': 'off', 'trx': 'on', 'device_online': true});
      // Amp's own power telemetry reports OFF (powered-down at the device).
      store.applyState('muehle/hf/pa', {'power': 'off'});
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'PA remote-on relay is off.');
      expect(tester.widget<Text>(statusLine).style!.color, AppTheme.amber);
    });

    testWidgets('says the relay state is unknown when hf/switch is silent, not a fabricated OFF', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaHealthy();
      // Strip the switch slot entirely: silence must not become an
      // affirmative open-relay claim.
      store.apply('muehle/hf/switch/status', '', true);
      store.apply('muehle/hf/switch/state', '', true);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const PaPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'PA remote-on relay state is unknown.');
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

      // …then drains slowly (1200 W / 10 s): partway down at 4 s.
      await tester.pump(const Duration(seconds: 1));
      final mid = peakX();
      expect(mid, lessThan(atPeak));

      // 800 W is gone by ~9 s; at zero the marker parks at the origin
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

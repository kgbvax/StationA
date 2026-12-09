import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/bus_store.dart';
import 'package:hf_console/ui/theme.dart';
import 'package:hf_console/ui/widgets/tuner_panel.dart';
import '../../support/fake_mqtt_service.dart';
import '../../support/fixtures.dart';
import '../../support/test_harness.dart';

void main() {
  final statusLine = find.byKey(const ValueKey('panel-status-line'));
  String statusText(WidgetTester t) => t.widget<Text>(statusLine).data!;
  Finder segment(String which) => find.byKey(ValueKey('Tuner path-$which'));
  Color segmentFill(WidgetTester t, String which) => t.widget<Container>(segment(which)).color ?? Colors.transparent;

  group('TunerPanel', () {
    testWidgets('offline: one plain sentence, nothing selected, no taps', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'TGXL is offline.');
      expect(find.textContaining('OFFLINE'), findsNothing);
      expect(segmentFill(tester, 'first'), Colors.transparent);
      expect(segmentFill(tester, 'second'), Colors.transparent);
      await tester.tap(find.text('Bypass'), warnIfMissed: false);
      await tester.tap(find.text('Tune'), warnIfMissed: false);
      await tester.pumpAndSettle();
      expect(mqtt.publishes, isEmpty);
    });

    testWidgets('shows a fault as a red sentence-case line', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setTuner(inline: true, fault: 'high swr');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'Fault: High SWR.');
      expect(tester.widget<Text>(statusLine).style!.color, AppTheme.red);
    });

    testWidgets('bypass is a normal state: no status line, same selected style as in line', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setTuner(inline: false);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      expect(statusLine, findsNothing);
      expect(find.textContaining('BYPASS'), findsNothing);
      expect(find.text('Bypass'), findsOneWidget); // the switch only
      expect(segmentFill(tester, 'second'), AppTheme.accent);
      expect(segmentFill(tester, 'first'), Colors.transparent);

      store.setTuner(inline: true);
      await tester.pumpAndSettle();
      expect(segmentFill(tester, 'first'), AppTheme.accent);
      expect(segmentFill(tester, 'second'), Colors.transparent);
    });

    testWidgets('a tap on Bypass while in line publishes set_inline false', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setTuner(inline: true);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      await tester.tap(find.text('In line'));
      await tester.pumpAndSettle();
      expect(mqtt.publishes, isEmpty); // already in line

      await tester.tap(find.text('Bypass'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.topic, 'muehle/hf/tuner/cmd');
      expect(mqtt.publishes.first.payload, contains('set_inline'));
      expect(mqtt.publishes.first.payload, contains('false'));
      expect(mqtt.publishes.first.retain, isFalse);
    });

    testWidgets('a tap on In line while bypassed puts the tuner back in line', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setTuner(inline: false);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      await tester.tap(find.text('In line'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.payload, contains('set_inline'));
      expect(mqtt.publishes.first.payload, contains('true'));
    });

    testWidgets('standby: red line, no position lit, In line leaves it', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setTuner(inline: false, operate: false);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'Tuner in standby: all antennas are disconnected.');
      expect(tester.widget<Text>(statusLine).style!.color, AppTheme.red);
      expect(segmentFill(tester, 'first'), Colors.transparent);
      expect(segmentFill(tester, 'second'), Colors.transparent);

      await tester.tap(find.text('In line'));
      await tester.pumpAndSettle();
      expect(mqtt.publishes.single.payload, contains('true'));
    });

    testWidgets('high SWR shows as an amber line', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setTuner(inline: true, swr: 2.4);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'High SWR: 2.4.');
      expect(tester.widget<Text>(statusLine).style!.color, AppTheme.amber);
    });

    testWidgets('a refused tune shows as a red line', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setTuner(tuneRefused: 'PA is enabled');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      expect(statusText(tester), 'Tune refused: PA is enabled.');
      expect(tester.widget<Text>(statusLine).style!.color, AppTheme.red);
    });

    testWidgets('locks tune taps while settling', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setTuner(settling: true);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const TunerPanel()));
      await tester.pumpAndSettle();

      expect(find.text('Tuning…'), findsOneWidget);
      final mem = tester.widget<ElevatedButton>(find.widgetWithText(ElevatedButton, 'Tuning…').first);
      expect(mem.onPressed, isNull);

      await tester.tap(find.widgetWithText(ElevatedButton, 'Tuning…').first, warnIfMissed: false);
      await tester.pumpAndSettle();
      expect(mqtt.publishes, isEmpty);
    });
  });
}

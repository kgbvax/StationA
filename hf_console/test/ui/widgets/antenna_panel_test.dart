import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/bus_store.dart';
import 'package:hf_console/ui/theme.dart';
import 'package:hf_console/ui/widgets/antenna_panel.dart';
import '../../support/fake_mqtt_service.dart';
import '../../support/fixtures.dart';
import '../../support/test_harness.dart';

// Resolve the effective background color of a labelled action button.
Color buttonBg(WidgetTester tester, String label) {
  final btn = tester.widget<ElevatedButton>(find.widgetWithText(ElevatedButton, label));
  return btn.style!.backgroundColor!.resolve({})!;
}

void main() {
  group('AntennaPanel', () {
    testWidgets('shows selected port and mode', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'port4', settled: true, mode: 'auto');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      // port2 is not wired at Mühle and must not appear; port5 is not
      // offered in the console either. port3 carries the 40 m Vertical.
      expect(find.textContaining('PORT 2'), findsNothing);
      expect(find.textContaining('PORT 3'), findsNothing);
      expect(find.textContaining('PORT 5'), findsNothing);
      expect(find.widgetWithText(ElevatedButton, 'VERTICAL'), findsOneWidget);
    });

    testWidgets('publishes antenna-select request in auto mode', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'off', mode: 'auto');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      // port4's map label is 'Ultrabeam'; the button carries the label.
      await tester.tap(find.widgetWithText(ElevatedButton, 'ULTRABEAM'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.topic, 'muehle/hf/antenna-select/cmd');
      expect(mqtt.publishes.first.payload, contains('port4'));
    });

    testWidgets('switching to manual publishes manual mode', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'off', mode: 'auto');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(find.widgetWithText(ElevatedButton, 'MANUAL'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.topic, 'muehle/hf/antenna-select/cmd');
      expect(mqtt.publishes.first.payload, contains('manual'));
    });

    testWidgets('in manual mode port buttons drive ant-switch directly', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'off', mode: 'manual');
      // Direct-drive requires confirmed RX (fail-closed hot-switch guard).
      store.setRadio();

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(find.widgetWithText(ElevatedButton, 'FAN DIPOLE'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.topic, 'muehle/hf/ant-switch/cmd');
      expect(mqtt.publishes.first.payload, contains('port6'));
    });

    testWidgets('publishes ant-switch directly when selector is offline', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setOnline('muehle/hf/ant-switch');
      store.applyState('muehle/hf/ant-switch', {
        'selected': 'off',
        'settled': true,
        'device_online': true,
      });
      store.setBridgeOffline('muehle/hf/antenna-select');
      // Direct-drive requires confirmed RX (fail-closed hot-switch guard).
      store.setRadio();

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(find.widgetWithText(ElevatedButton, 'DUMMY'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.topic, 'muehle/hf/ant-switch/cmd');
      expect(mqtt.publishes.first.payload, contains('port1'));
    });

    testWidgets('grounded state renders the GND button in solid red', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'off', settled: true, mode: 'auto');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(buttonBg(tester, 'GND'), AppTheme.red);
      // The other ports stay chrome-coloured.
      expect(buttonBg(tester, 'ULTRABEAM'), isNot(AppTheme.red));
    });

    testWidgets('non-grounded selection does not render red', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'port4', settled: true, mode: 'auto');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(buttonBg(tester, 'ULTRABEAM'), isNot(AppTheme.red));
      expect(buttonBg(tester, 'GND'), isNot(AppTheme.red));
    });

    testWidgets('manual mode renders the MANUAL button in solid amber', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'port4', settled: true, mode: 'manual');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      // Amber, not red: manual is an operator hold, not an error.
      expect(buttonBg(tester, 'MANUAL'), AppTheme.amber);
      expect(buttonBg(tester, 'AUTO'), isNot(AppTheme.red));
    });

    group('cold-switch guard (fail closed)', () {
      // Manual mode = direct drive; the guard applies only there (with the
      // reconciler online it arbitrates the RF-inhibit ordering itself).
      Future<BusStore> seedManual(BusStore store) async {
        store.setAntenna(selected: 'port4', settled: true, mode: 'manual');
        return store;
      }

      testWidgets('blocks direct taps while the radio reports TX', (tester) async {
        final store = BusStore();
        final mqtt = FakeMqttService(store);
        await seedManual(store);
        store.setRadio(tx: 'tx');

        await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
        await tester.pumpAndSettle();

        expect(find.text('RF ON'), findsNothing);
        expect(
          tester.widget<ElevatedButton>(find.widgetWithText(ElevatedButton, 'ULTRABEAM')).onPressed,
          isNull,
        );
        await tester.tap(find.widgetWithText(ElevatedButton, 'ULTRABEAM'), warnIfMissed: false);
        await tester.pumpAndSettle();
        expect(mqtt.publishes, isEmpty);
      });

      testWidgets('blocks direct taps on a tune carrier without the tx bit', (tester) async {
        final store = BusStore();
        final mqtt = FakeMqttService(store);
        await seedManual(store);
        store.setRadio(tuning: true);

        await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
        await tester.pumpAndSettle();

        await tester.tap(find.widgetWithText(ElevatedButton, 'ULTRABEAM'), warnIfMissed: false);
        await tester.pumpAndSettle();
        expect(mqtt.publishes, isEmpty);
      });

      testWidgets('blocks direct taps when the PA reports keyed', (tester) async {
        final store = BusStore();
        final mqtt = FakeMqttService(store);
        await seedManual(store);
        store.setRadio();
        store.setOnline('muehle/hf/pa');
        store.applyState('muehle/hf/pa', {'keyed': 'tx', 'device_online': true});

        await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
        await tester.pumpAndSettle();

        await tester.tap(find.widgetWithText(ElevatedButton, 'ULTRABEAM'), warnIfMissed: false);
        await tester.pumpAndSettle();
        expect(mqtt.publishes, isEmpty);
      });

      testWidgets('blocks direct taps when the radio state is unknown — fail closed', (tester) async {
        final store = BusStore();
        final mqtt = FakeMqttService(store);
        await seedManual(store);
        // No muehle/hf/radio state at all: unknown must mean block, not rx.

        await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
        await tester.pumpAndSettle();

        expect(find.text('RF ?'), findsNothing);
        expect(
          tester.widget<ElevatedButton>(find.widgetWithText(ElevatedButton, 'ULTRABEAM')).onPressed,
          isNull,
        );
        await tester.tap(find.widgetWithText(ElevatedButton, 'ULTRABEAM'), warnIfMissed: false);
        await tester.pumpAndSettle();
        expect(mqtt.publishes, isEmpty);
      });

      testWidgets('allows direct taps with confirmed RX — the guard is exclusive, not blanket', (tester) async {
        final store = BusStore();
        final mqtt = FakeMqttService(store);
        await seedManual(store);
        store.setRadio(); // online, tx rx

        await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
        await tester.pumpAndSettle();

        await tester.tap(find.widgetWithText(ElevatedButton, 'ULTRABEAM'));
        await tester.pumpAndSettle();
        expect(mqtt.publishes.length, 1);
        expect(mqtt.publishes.first.topic, 'muehle/hf/ant-switch/cmd');
      });
    });

    testWidgets('unknown ant-switch state renders Unknown, not red Grounded', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      // Bridge dead since before connect: no retained /state at all.
      store.setBridgeOffline('muehle/hf/ant-switch');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      // No header anymore: an unknown state must not paint Grounded red.
      // No header anymore; unknown state must not paint the GND button red.
      expect(buttonBg(tester, 'GND'), isNot(AppTheme.red));
    });
  });

  group('AntennaPanel band choice', () {
    void setChoice(BusStore store, {String mode = 'auto', bool selectOnline = true}) {
      store.setAntenna(selected: 'port3', settled: true, mode: mode);
      store.applyState('muehle/hf/antenna-select', {
        'mode': mode,
        'device_online': true,
        'band_choice': {
          'band': '40m',
          'options': ['port3', 'port6'],
          'selected': 'port3',
        },
      });
      if (!selectOnline) store.applyStatus('muehle/hf/antenna-select', 'offline');
    }

    Finder key(String label) => find.widgetWithText(ElevatedButton, label);

    testWidgets('no second row: the port keys carry the choice', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      setChoice(store);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(key('VERTICAL'), findsOneWidget);
      expect(key('FAN DIPOLE'), findsOneWidget);
      expect(find.text('40M'), findsNothing);
    });

    testWidgets('an option key sends an unretained choose, not a hold', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      setChoice(store);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(key('FAN DIPOLE'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.topic, 'muehle/hf/antenna-select/cmd');
      expect(mqtt.publishes.first.retain, isFalse);
      expect(jsonDecode(mqtt.publishes.first.payload), {
        'choose': {'band': '40m', 'port': 'port6'},
      });
    });

    testWidgets('a key outside the options is still a hold', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      setChoice(store);

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(key('ULTRABEAM'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(jsonDecode(mqtt.publishes.first.payload), {'request': 'port4'});
    });

    testWidgets('in manual an option key drives the switch directly', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      setChoice(store, mode: 'manual');
      store.setRadio();

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      await tester.tap(key('FAN DIPOLE'));
      await tester.pumpAndSettle();

      expect(mqtt.publishes.length, 1);
      expect(mqtt.publishes.first.topic, 'muehle/hf/ant-switch/cmd');
    });

    testWidgets('disabled under an ant-mode lock', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      setChoice(store);
      store.setAntMode('storm');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(tester.widget<ElevatedButton>(key('FAN DIPOLE')).onPressed, isNull);
      await tester.tap(key('FAN DIPOLE'), warnIfMissed: false);
      expect(mqtt.publishes, isEmpty);
    });
  });

  group('AntennaPanel band filter', () {
    bool enabled(WidgetTester tester, String label) =>
        tester.widget<ElevatedButton>(find.widgetWithText(ElevatedButton, label)).onPressed != null;

    testWidgets('auto on 40m offers only Vertical and Fan dipole', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'port3', mode: 'auto');
      store.setRadio(freqHz: 7074000, band: '40m');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(enabled(tester, 'VERTICAL'), isTrue);
      expect(enabled(tester, 'FAN DIPOLE'), isTrue);
      expect(enabled(tester, 'ULTRABEAM'), isFalse);
      expect(enabled(tester, 'DUMMY'), isFalse);
      expect(enabled(tester, 'GND'), isFalse);
      // AUTO / MANUAL stay live.
      expect(enabled(tester, 'MANUAL'), isTrue);

      await tester.tap(find.widgetWithText(ElevatedButton, 'ULTRABEAM'), warnIfMissed: false);
      await tester.pumpAndSettle();
      expect(mqtt.publishes, isEmpty);
    });

    testWidgets('auto on 30m offers Vertical and Fan dipole', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'port3', mode: 'auto');
      store.setRadio(freqHz: 10136000, band: '30m');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(enabled(tester, 'VERTICAL'), isTrue);
      expect(enabled(tester, 'FAN DIPOLE'), isTrue);
      expect(enabled(tester, 'ULTRABEAM'), isFalse);
    });

    testWidgets('auto on 20m offers only the Ultrabeam', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'port4', mode: 'auto');
      store.setRadio(); // 20m

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(enabled(tester, 'ULTRABEAM'), isTrue);
      expect(enabled(tester, 'VERTICAL'), isFalse);
      expect(enabled(tester, 'FAN DIPOLE'), isFalse);
    });

    testWidgets('an unlisted band falls back to the fan dipole', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'port6', mode: 'auto');
      store.setRadio(freqHz: 1840000, band: '160m');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(enabled(tester, 'FAN DIPOLE'), isTrue);
      expect(enabled(tester, 'ULTRABEAM'), isFalse);
      expect(enabled(tester, 'VERTICAL'), isFalse);
    });

    testWidgets('manual on 40m offers every antenna', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'port3', mode: 'manual');
      store.setRadio(freqHz: 7074000, band: '40m');

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      for (final l in ['GND', 'DUMMY', 'VERTICAL', 'ULTRABEAM', 'FAN DIPOLE']) {
        expect(enabled(tester, l), isTrue, reason: l);
      }
    });

    testWidgets('unknown band: no filter', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setAntenna(selected: 'off', mode: 'auto');
      // No radio state at all.

      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const AntennaPanel()));
      await tester.pumpAndSettle();

      expect(enabled(tester, 'ULTRABEAM'), isTrue);
      expect(enabled(tester, 'VERTICAL'), isTrue);
    });
  });
}

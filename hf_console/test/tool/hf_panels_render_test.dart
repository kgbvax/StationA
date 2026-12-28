// hf_panels_render_test.dart — renders the tablet HF page with the PA
// offline and the tuner in bypass (the case the PA and tuner panels were
// reworked for), plus a healthy and a transmitting station, to PNGs under
// $HF_PANELS_OUT (default /tmp/hfpanels). Skipped unless HF_PANELS_RENDER=1.

import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/bus_store.dart';
import 'package:hf_console/ui/screens/console_screen.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../support/fake_mqtt_service.dart';
import '../support/fixtures.dart';
import '../support/render_support.dart';
import '../support/station_fixtures.dart';
import '../support/test_harness.dart';

void main() {
  final enabled = Platform.environment['HF_PANELS_RENDER'] == '1';

  testWidgets('render the HF page panels', skip: !enabled, (tester) async {
    await tester.runAsync(loadRenderFonts);
    SharedPreferences.setMockInitialValues({});
    final dir = Directory(Platform.environment['HF_PANELS_OUT'] ?? '/tmp/hfpanels')..createSync(recursive: true);
    setTabletView(tester);

    final cases = <String, void Function(BusStore)>{
      'pa-offline-bypass': (s) {
        s.applyState('muehle/hf/pa', {
          'device_online': false, 'power': 'on', 'mode': 'standby', 'keyed': 'rx', 'fwd_power_w': 0,
          'swr': 1.0, 'fault': 'none', 'error': '',
        });
        s.applyState('muehle/hf/tuner', {'device_online': true, 'inline': false, 'swr': 1.12, 'settling': false, 'fault': ''});
      },
      'running': (s) {},
      'pa-warmup': (s) {
        s.applyMeta('muehle/hf/pa', {
          'device': {'model': 'OM2000A+'},
          'expose': {'fields': [{'key': 'power', 'writable': true}]},
        });
        s.applyState('muehle/hf/pa', {
          'device_online': true, 'power': 'on', 'mode': 'standby', 'keyed': 'inhibited', 'pa_state': 'WARMUP',
          'warmup_s': 149, 'fwd_power_w': 0, 'swr': 0, 'fault': 'none',
        });
      },
      'pa-power-on': (s) => s.applyMeta('muehle/hf/pa', {
        'device': {'model': 'OM2000A+'},
        'expose': {'fields': [{'key': 'power', 'writable': true}]},
      }),
      'tx': (s) => s.seedScenario(StationScenario.tx),
      'pa-1100w': (s) => s.applyState('muehle/hf/pa', {'fwd_power_w': 1100, 'keyed': 'tx', 'mode': 'operate'}),
    };
    for (final MapEntry(key: name, value: bend) in cases.entries) {
      final store = BusStore()..seedScenario(StationScenario.running);
      bend(store);
      final key = GlobalKey();
      await tester.pumpWidget(TestHarness(
        store: store,
        mqtt: FakeMqttService(store),
        child: RepaintBoundary(key: key, child: const ConsoleScreen()),
      ));
      await tester.pump(const Duration(milliseconds: 100));
      await shootPng(tester, key, '${dir.path}/$name.png');
    }
  });
}

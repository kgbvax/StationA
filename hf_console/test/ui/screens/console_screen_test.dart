import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:hf_console/dxspot/dxspot_service.dart';
import 'package:hf_console/store/bus_store.dart';
import 'package:hf_console/store/dvk_auto_repeat.dart';
import 'package:hf_console/ui/auto/auto_page.dart';
import 'package:hf_console/ui/screens/console_screen.dart';
import 'package:hf_console/ui/widgets/ant_mode_panel.dart';
import 'package:hf_console/ui/widgets/cam_record_controls.dart';
import 'package:hf_console/ui/widgets/dvk_panel.dart';
import 'package:hf_console/ui/widgets/dx_map_container.dart';
import 'package:hf_console/ui/widgets/station_schematic.dart';
import 'package:hf_console/ui/widgets/trx_panel.dart';
import '../../support/fake_mqtt_service.dart';
import '../../support/fixtures.dart';
import '../../support/test_harness.dart';

void main() {
  // The console stores the page it shows. Each test starts with no stored
  // page, so it opens on HF.
  setUp(() => SharedPreferences.setMockInitialValues({}));

  group('last page', () {
    Future<void> pump(WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      addTearDown(() => tester.binding.setSurfaceSize(null));
      final store = BusStore()..setRadio()..setPaHealthy();
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));
    }

    testWidgets('the console opens on the page that it showed last', (tester) async {
      SharedPreferences.setMockInitialValues({consolePageKey: '75auto'});
      await pump(tester);
      expect(find.byType(AutoPage), findsOneWidget);
    });

    testWidgets('an unknown page keeps the HF page', (tester) async {
      SharedPreferences.setMockInitialValues({consolePageKey: 'nope'});
      await pump(tester);
      expect(find.byType(AutoPage), findsNothing);
    });

    testWidgets('a tap on a page tab stores the page', (tester) async {
      SharedPreferences.setMockInitialValues({});
      await pump(tester);
      await tester.tap(find.widgetWithText(InkWell, '75AUTO'));
      await tester.pump(const Duration(milliseconds: 100));
      expect((await SharedPreferences.getInstance()).getString(consolePageKey), '75auto');
    });
  });

  group('DVK auto-repeat off the HF page', () {
    testWidgets('leaving the HF page pauses an armed loop and stops its message', (tester) async {
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      addTearDown(() => tester.binding.setSurfaceSize(null));
      final store = BusStore()..setRadio()..setPaHealthy();
      store.markConnected(scheduleGraceNotify: false);
      final mqtt = FakeMqttService(store);
      final auto = DvkAutoRepeat(store, mqtt);
      addTearDown(auto.dispose);
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, dvkAuto: auto, child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      auto.enter(1, 1, 10);
      expect(auto.phase, DvkAutoPhase.starting);
      mqtt.resetPublishes();

      await tester.tap(find.widgetWithText(InkWell, '75AUTO'));
      await tester.pump(const Duration(milliseconds: 100));

      expect(auto.isAuto(1), isTrue, reason: 'still armed');
      expect(auto.phase, DvkAutoPhase.paused);
      expect(mqtt.publishes.map((p) => p.payload).join(), contains('dvk_stop'));
      await tester.pump(const Duration(seconds: 4));
    });
  });

  group('RF annunciator', () {
    Future<void> pumpWith(WidgetTester tester, BusStore store) async {
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));
    }

    testWidgets('RX: dim RX tile', (tester) async {
      final store = BusStore()..setRadio()..setPaHealthy();
      await pumpWith(tester, store);
      expect(find.descendant(of: find.byKey(const ValueKey('rf-annunciator')), matching: find.text('RX')), findsOneWidget);
    });

    testWidgets('sits right of the page tabs, not ahead of them', (tester) async {
      final store = BusStore()..setRadio()..setPaHealthy();
      await pumpWith(tester, store);
      final tile = tester.getRect(find.byKey(const ValueKey('rf-annunciator')));
      final camTab = tester.getRect(find.text('CAM').first);
      expect(tile.left, greaterThan(camTab.right));
    });

    testWidgets('radio TX lights TX', (tester) async {
      final store = BusStore()..setRadio(tx: 'tx');
      await pumpWith(tester, store);
      expect(find.descendant(of: find.byKey(const ValueKey('rf-annunciator')), matching: find.text('TX')), findsOneWidget);
    });

    testWidgets('PA keyed alone still counts as TX', (tester) async {
      final store = BusStore()..setRadio()..setPaTransmitting();
      await pumpWith(tester, store);
      expect(find.descendant(of: find.byKey(const ValueKey('rf-annunciator')), matching: find.text('TX')), findsOneWidget);
    });

    testWidgets('tune carrier alone shows TUNE', (tester) async {
      final store = BusStore()..setRadio(tuning: true);
      await pumpWith(tester, store);
      expect(find.descendant(of: find.byKey(const ValueKey('rf-annunciator')), matching: find.text('TUNE')), findsOneWidget);
    });
  });

  group('TRX band row', () {
    testWidgets('seven bands on one row, each with its band-colour stripe', (tester) async {
      final store = BusStore()..setRadio();
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      final ys = {
        for (final b in ['80m', '40m', '20m', '17m', '15m', '12m', '10m'])
          tester.getCenter(find.text(b)).dy.round()
      };
      expect(ys, hasLength(1));
      expect(find.byKey(const ValueKey('band-stripe-20m')), findsOneWidget);
    });

    testWidgets('unbound mic buttons say Assign', (tester) async {
      final store = BusStore()..setRadio();
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.text('Assign'), findsNWidgets(3));
      expect(find.text('none loaded'), findsOneWidget);
    });
  });

  group('75AUTO page', () {
    testWidgets('the tab after CAM opens the page, which has no RX/TX annunciator', (tester) async {
      final store = BusStore()..setAutoOp();
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));
      expect(tester.getRect(find.text('75AUTO')).left, greaterThan(tester.getRect(find.text('CAM')).right));
      await tester.tap(find.text('75AUTO'));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.byType(AutoPage), findsOneWidget);
      expect(find.byKey(const ValueKey('rf-annunciator')), findsNothing);
    });

    testWidgets('phone: the 75AUTO page has no RX/TX annunciator, the other pages keep it', (tester) async {
      final store = BusStore()..setAutoOp();
      tester.view.physicalSize = const Size(2400, 1080);
      tester.view.devicePixelRatio = 2.625;
      addTearDown(tester.view.reset);
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.byKey(const ValueKey('rf-annunciator')), findsOneWidget);
      await tester.tap(find.widgetWithText(InkWell, '75AUTO'));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.byType(AutoPage), findsOneWidget);
      expect(find.byKey(const ValueKey('rf-annunciator')), findsNothing);
    });
  });

  group('VHF map module', () {
    for (final page in ['UHF', 'CAM']) {
      testWidgets('$page tab (tablet) shows the Mercator-only VHF map with its STOP', (tester) async {
        final store = BusStore()..setSatRotator('muehle/uhf/az-rotator', axis: 'az', pos: 45);
        await tester.binding.setSurfaceSize(const Size(3600, 2400));
        await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
        await tester.pump(const Duration(milliseconds: 100));
        await tester.tap(find.text(page));
        await tester.pump(const Duration(milliseconds: 100));

        final map = tester.widget<DxMapContainer>(find.byType(DxMapContainer));
        expect(map.mercatorOnly, isTrue);
        expect(map.rotatorOverlay, isTrue);
        expect(find.descendant(of: find.byType(DxMapContainer), matching: find.text('STOP')), findsOneWidget);
      });
    }

    test('UHF and CAM maps subscribe to 6m/2m/70cm only; HF and Station to the HF bands', () {
      expect(dxBandsForPage('uhf'), {'6m', '2m', '70cm'});
      expect(dxBandsForPage('cam'), {'6m', '2m', '70cm'});
      const hf = {'160m', '80m', '60m', '40m', '30m', '20m', '17m', '15m', '12m', '10m'};
      expect(dxBandsForPage('hf'), hf);
      expect(dxBandsForPage('station'), hf);
    });

    testWidgets('the SNR gate follows the IC-9700 on UHF/CAM and the HF rig elsewhere', (tester) async {
      final store = BusStore()
        ..setRadio(mode: 'cw')
        ..applyState('muehle/uhf/radio', {'mode': 'fm'});
      final dx = DxSpotService();
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), dxSpot: dx, child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      for (final (tab, radio, family) in [
        ('UHF', 'muehle/uhf/radio', 'ssb'),
        ('CAM', 'muehle/uhf/radio', 'ssb'),
        ('HF', 'muehle/hf/radio', 'cw'),
      ]) {
        await tester.tap(find.text(tab));
        await tester.pump(const Duration(milliseconds: 100));
        expect(dx.modeRadio, radio, reason: tab);
        expect(dx.filter.mode, family, reason: tab);
      }
    });

    testWidgets('HF tab keeps the switchable HF map', (tester) async {
      final store = BusStore()..setRotator(az: 120);
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));
      final map = tester.widget<DxMapContainer>(find.byType(DxMapContainer));
      expect(map.mercatorOnly, isFalse);
      expect(map.rotatorOverlay, isFalse);
    });

    testWidgets('phone CAM tab has exactly one recording card', (tester) async {
      final store = BusStore();
      await tester.binding.setSurfaceSize(const Size(1170, 2532)); // dpr 3 → 390×844
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));
      await tester.tap(find.text('CAM'));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.byType(CamRecordControls), findsOneWidget);
    });
  });

  group('ConsoleScreen layout', () {
    testWidgets('HF page renders all main modules at 1920x1200', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPower();
      store.setPaHealthy();
      store.setTuner();
      store.setRotator(az: 120.0);
      store.setUltrabeam();
      store.setAntenna();
      store.setRadio();

      await tester.binding.setSurfaceSize(const Size(1920, 1200));
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const ConsoleScreen()));
      // The antenna panel has a continuously repeating pending-dot animation,
      // so pumpAndSettle would time out. Pump a fixed frame instead.
      await tester.pump(const Duration(milliseconds: 100));

      // Module titles visible in the HF layout (CardHeader renders uppercase).
      // Titles carry the role; the status pill carries the device name.
      expect(find.text('PA'), findsOneWidget);
      expect(find.text('TUNER'), findsOneWidget);
      expect(find.text('TRX'), findsOneWidget);
      expect(find.textContaining('OM2000A+'), findsWidgets);
      expect(find.textContaining('ULTRABEAM'), findsWidgets);
      // The routing panel has no header row anymore; its GND port
      // button is the module's marker.
      expect(find.text('GND'), findsOneWidget);
      // Faults bar is shown on the HF page.
      expect(find.text('FAULTS'), findsOneWidget);
    });

    testWidgets('tablet HF: DVK keys at the bottom left, TRX in the rail', (tester) async {
      final store = BusStore()..setRadio(rxInput: 'ant1');
      // Earlier tests leave a binding surface size behind; size the view instead.
      await tester.binding.setSurfaceSize(null);
      tester.view.devicePixelRatio = 1.5;
      tester.view.physicalSize = const Size(1920, 1200); // Lenovo Tab, 1280×800
      addTearDown(tester.view.reset);
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      final dvk = tester.getRect(find.byType(DvkPanel));
      final map = tester.getRect(find.byType(DxMapContainer));
      final trx = tester.getRect(find.byType(TrxPanel));
      expect(dvk.left, closeTo(0, 1)); // inside the pane's 1 px border
      expect(dvk.bottom, closeTo(800, 1));
      expect(dvk.top, greaterThanOrEqualTo(map.bottom));
      expect(dvk.right, lessThanOrEqualTo(trx.left));
      // The strip is one row of keys; the map keeps the rest.
      expect(dvk.height, lessThan(80));
      expect(map.height, greaterThan(300));
    });

    testWidgets('antenna mode is on the Station page, not on HF', (tester) async {
      final store = BusStore()..setRadio(rxInput: 'ant1');
      await tester.binding.setSurfaceSize(null);
      tester.view.devicePixelRatio = 1.5;
      tester.view.physicalSize = const Size(1920, 1200);
      addTearDown(tester.view.reset);
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.byType(AntModePanel), findsNothing); // the console opens on HF

      await tester.tap(find.text('Station'));
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.byType(AntModePanel), findsOneWidget);
    });

    testWidgets('phone HF: DVK keys pinned at the bottom while the column scrolls', (tester) async {
      final store = BusStore()..setRadio(rxInput: 'ant1');
      // Earlier tests leave a binding surface size behind; size the view instead.
      await tester.binding.setSurfaceSize(null);
      // 540×960 logical: the phone branch (shortestSide < 600), wide enough
      // that the test font (Ahem, every glyph a full em box) fits the top bar.
      tester.view.devicePixelRatio = 3;
      tester.view.physicalSize = const Size(1620, 2880);
      addTearDown(tester.view.reset);
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      final before = tester.getRect(find.byType(DvkPanel));
      expect(before.bottom, closeTo(960, 1));
      expect(before.left, closeTo(0, 1));
      await tester.drag(find.byType(SingleChildScrollView).first, const Offset(0, -2000));
      await tester.pump(const Duration(milliseconds: 100));
      expect(tester.getRect(find.byType(DvkPanel)), before);
      // The TRX card (with the RX antenna) is reachable in the column.
      expect(find.byType(TrxPanel), findsOneWidget);
    });

    testWidgets('station page renders power and climate modules', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPower();

      await tester.binding.setSurfaceSize(const Size(1920, 1200));
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      // Open station page via the top bar.
      await tester.tap(find.text('Station'));
      await tester.pump(const Duration(milliseconds: 100));

      expect(find.text('STOP'), findsOneWidget);
      // The top bar carries no link dot and no offline count on any page.
      expect(find.text('MQTT'), findsNothing);
      expect(find.textContaining(RegExp(r'\d+ offline')), findsNothing);
      expect(find.textContaining('all online'), findsNothing);
      expect(find.text('PSU 13.8V'), findsOneWidget);
    });

    testWidgets('UHF page renders the sat rotator panel (tablet layout)',
        (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setSatRotator('muehle/uhf/az-rotator', axis: 'az', pos: 45, target: 90);
      store.setSatRotator('muehle/uhf/el-rotator', axis: 'el', pos: 10);
      store.setPolCtrl(pol: 'cl');

      // setSurfaceSize is in physical pixels (test dpr 3.0): 3600x2400 →
      // logical 1200x800, shortestSide 800 → the tablet branch.
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      await tester.tap(find.text('UHF'));
      await tester.pump(const Duration(milliseconds: 100));

      expect(find.textContaining('SAT ROTATORS'), findsOneWidget);
      expect(find.text('AZIMUTH'), findsOneWidget);
      expect(find.text('ELEVATION'), findsOneWidget);
      expect(find.byKey(const ValueKey('sat-stop')), findsOneWidget);
      // The placeholder is gone.
      expect(find.text('UHF controls are not yet wired.'), findsNothing);
      // Tier 2: the polarization control renders below the sat-ops panel,
      // with the current phase from /state readback.
      expect(find.textContaining('X-QUAD POLARIZATION'), findsOneWidget);
      expect(find.text('CIRCULAR LEFT'), findsOneWidget);
      for (final pol in ['h', 'v', 'cl', 'cr']) {
        expect(find.byKey(ValueKey('pol-btn-$pol')), findsOneWidget);
      }
    });

    testWidgets('UHF page renders the sat rotator panel (phone layout)',
        (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setSatRotator('muehle/uhf/az-rotator', axis: 'az', pos: 45);
      store.setSatRotator('muehle/uhf/el-rotator', axis: 'el', pos: 10);

      // 1650x2640 physical → logical 550x880, shortestSide 550 < 600 → the
      // phone reflow branch. (Real-iPhone widths are not usable here: below
      // roughly 450 logical the HF page — pumped before the UHF tab can be
      // opened — trips a pre-existing DVK-panel overflow unrelated to U8.)
      await tester.binding.setSurfaceSize(const Size(1650, 2640));
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      await tester.tap(find.text('UHF'));
      await tester.pump(const Duration(milliseconds: 100));

      expect(find.textContaining('SAT ROTATORS'), findsOneWidget);
      expect(find.byKey(const ValueKey('sat-stop')), findsOneWidget);
      // Tier 2: the polarization panel is on the phone reflow too.
      expect(find.textContaining('X-QUAD POLARIZATION'), findsOneWidget);
      expect(find.byKey(const ValueKey('pol-btn-cl')), findsOneWidget);
    });

    testWidgets('tablet: the settings button stays on the tab row on every page', (tester) async {
      await tester.binding.setSurfaceSize(null); // left over from other tests
      tester.view.devicePixelRatio = 1.5;
      tester.view.physicalSize = const Size(1920, 1200); // Lenovo Tab, 1280×800
      addTearDown(tester.view.reset);
      final store = BusStore()..setPower();
      await tester.pumpWidget(TestHarness(store: store, mqtt: FakeMqttService(store), child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      Rect? tab;
      for (final page in ['HF', 'Station', 'UHF', 'CAM', '75AUTO']) {
        await tester.tap(find.widgetWithText(InkWell, page));
        await tester.pump(const Duration(milliseconds: 100));
        final last = tester.getRect(find.widgetWithText(InkWell, '75AUTO'));
        final gear = tester.getRect(find.byIcon(Icons.tune));
        expect(gear.left, greaterThan(last.right), reason: page);
        expect(gear.center.dy, inInclusiveRange(last.top, last.bottom), reason: page);
        // The tabs do not move or change size between the pages.
        expect(last, tab ??= last, reason: page);
      }
    });

    testWidgets('page switches keep the top-bar toggles at the same position',
        (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPower();
      store.setSatRotator('muehle/uhf/az-rotator', axis: 'az', pos: 45);
      store.setSatRotator('muehle/uhf/el-rotator', axis: 'el', pos: 10);

      // Tablet branch (see the UHF tablet test for the dpr arithmetic).
      await tester.binding.setSurfaceSize(const Size(3600, 2400));
      await tester.pumpWidget(TestHarness(store: store, mqtt: mqtt, child: const ConsoleScreen()));
      await tester.pump(const Duration(milliseconds: 100));

      // All pages share the _TabletShell: the toggle rail sits in the
      // right column at one fixed spot, the map rail stays left (except on
      // Station, whose left pane is the station schematic), and the
      // faults bar renders exactly once per page (inside the rail).
      Offset uhfTab() => tester.getTopLeft(find.widgetWithText(InkWell, 'UHF'));
      final onHf = uhfTab();
      expect(find.byType(DxMapContainer), findsOneWidget);
      expect(find.text('FAULTS'), findsOneWidget);

      await tester.tap(find.text('UHF'));
      await tester.pump(const Duration(milliseconds: 100));
      expect(uhfTab(), onHf);
      expect(find.byType(DxMapContainer), findsOneWidget);
      expect(find.text('FAULTS'), findsOneWidget);

      await tester.tap(find.text('Station'));
      await tester.pump(const Duration(milliseconds: 100));
      expect(uhfTab(), onHf);
      // Station keeps the split; its left pane is the schematic, not a map.
      expect(find.byType(DxMapContainer), findsNothing);
      expect(find.byType(StationSchematic), findsOneWidget);
      expect(find.text('FAULTS'), findsOneWidget);
    });
  });
}

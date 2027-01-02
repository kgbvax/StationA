import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/bus_store.dart';
import 'package:hf_console/ui/widgets/pa_panel.dart';
import '../../support/fake_mqtt_service.dart';
import '../../support/fixtures.dart';
import '../../support/render_support.dart';
import '../../support/test_harness.dart';

// In its own file: the real fonts stay loaded for every later test of a file.
void main() {
  setUpAll(() async {
    TestWidgetsFlutterBinding.ensureInitialized();
    await loadRenderFonts();
  });

  // The card on a phone in portrait, with and without the power key.
  for (final powerKey in [false, true]) {
    testWidgets('the forward scale ends at 2000 W and its labels do not touch, power key $powerKey', (tester) async {
      final store = BusStore();
      final mqtt = FakeMqttService(store);
      store.setPaTransmitting(fwd: 1000, rfl: 20);
      if (powerKey) {
        store.applyMeta('muehle/hf/pa', {
          'expose': {
            'fields': [
              {'key': 'power', 'writable': true},
            ],
          },
        });
      }
      await tester.pumpWidget(
        TestHarness(
          store: store,
          mqtt: mqtt,
          child: const Center(child: SizedBox(width: 360, child: PaPanel())),
        ),
      );
      await tester.pump();
      expect(find.byKey(const ValueKey('pa-power')), powerKey ? findsOneWidget : findsNothing);
      var right = double.negativeInfinity;
      for (final label in ['0', '500', '1000', '1500', '2000']) {
        final r = tester.getRect(find.text(label));
        expect(r.left, greaterThan(right), reason: label);
        right = r.right;
      }
    });
  }
}

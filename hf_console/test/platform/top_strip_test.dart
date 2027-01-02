import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/platform/top_strip.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const channel = MethodChannel('hf_console/app');
  final messenger = TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;

  tearDown(() {
    messenger.setMockMethodCallHandler(channel, null);
    debugDefaultTargetPlatformOverride = null;
  });

  test('Android gives the height from the native side', () async {
    debugDefaultTargetPlatformOverride = TargetPlatform.android;
    messenger.setMockMethodCallHandler(channel, (call) async => call.method == 'topStrip' ? 39.5 : null);
    expect(await kioskTopStrip(), 39.5);
  });

  test('a native error or a missing method gives 0', () async {
    debugDefaultTargetPlatformOverride = TargetPlatform.android;
    expect(await kioskTopStrip(), 0);
    messenger.setMockMethodCallHandler(channel, (_) async => throw PlatformException(code: 'x'));
    expect(await kioskTopStrip(), 0);
  });

  test('iOS does not ask the native side', () async {
    debugDefaultTargetPlatformOverride = TargetPlatform.iOS;
    messenger.setMockMethodCallHandler(channel, (_) async => fail('no call expected'));
    expect(await kioskTopStrip(), 0);
  });
}

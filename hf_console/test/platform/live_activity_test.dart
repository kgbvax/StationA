import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/platform/live_activity.dart';
import 'package:hf_console/platform/presence_reminder.dart' show consolePageRequest;

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const channel = MethodChannel('test/live_activity');
  final messenger = TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;

  late List<MethodCall> calls;
  String? launchUrl;

  void fakeNative() {
    messenger.setMockMethodCallHandler(channel, (call) async {
      calls.add(call);
      if (call.method == 'takeLaunchUrl') {
        final url = launchUrl;
        launchUrl = null;
        return url;
      }
      return null;
    });
  }

  setUp(() {
    calls = [];
    launchUrl = null;
    consolePageRequest.value = null;
  });

  tearDown(() => messenger.setMockMethodCallHandler(channel, null));

  group('relayUrlFor', () {
    test('uses the broker host on the autopush port', () {
      expect(relayUrlFor('scmino'), 'http://scmino:8097');
      expect(relayUrlFor(' 100.82.232.82 '), 'http://100.82.232.82:8097');
    });

    test('puts an IPv6 address in brackets', () {
      expect(relayUrlFor('fd7a:115c:a1e0::1'), 'http://[fd7a:115c:a1e0::1]:8097');
    });

    test('without a broker host, uses the scmino address of station_hosts', () {
      expect(relayUrlFor(null), 'http://192.168.1.178:8097');
      expect(relayUrlFor(''), 'http://192.168.1.178:8097');
    });
  });

  group('cardPageOf', () {
    test('knows the 75AUTO page', () {
      expect(cardPageOf('hfconsole://75auto'), '75auto');
    });

    test('ignores an unknown page, another scheme, and null', () {
      expect(cardPageOf('hfconsole://radio'), isNull);
      expect(cardPageOf('https://75auto'), isNull);
      expect(cardPageOf(null), isNull);
    });
  });

  test('start gives Swift the relay address', () async {
    fakeNative();
    await LiveActivityLink(channel: channel).start('scmino');
    expect(calls.first.method, 'setRelay');
    expect(calls.first.arguments, 'http://scmino:8097');
  });

  test('a pending card URL at start opens the 75AUTO page', () async {
    fakeNative();
    launchUrl = 'hfconsole://75auto';
    await LiveActivityLink(channel: channel).start('scmino');
    expect(consolePageRequest.value, '75auto');
  });

  test('an unknown page in the URL is ignored', () async {
    fakeNative();
    launchUrl = 'hfconsole://nowhere';
    await LiveActivityLink(channel: channel).start('scmino');
    expect(consolePageRequest.value, isNull);
  });

  test('urlPending from Swift takes the URL', () async {
    fakeNative();
    await LiveActivityLink(channel: channel).start('scmino');
    launchUrl = 'hfconsole://75auto';
    await messenger.handlePlatformMessage(
      channel.name,
      channel.codec.encodeMethodCall(const MethodCall('urlPending')),
      (_) {},
    );
    expect(consolePageRequest.value, '75auto');
  });

  test('without the native side, nothing throws', () async {
    final link = LiveActivityLink(channel: channel);
    await link.start('scmino');
    await link.takeLaunchUrl();
    expect(consolePageRequest.value, isNull);
  });
}

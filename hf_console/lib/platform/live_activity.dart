/// The Dart side of the 75AUTO card (the iOS Live Activity).
///
/// The card itself is Swift: the widget extension draws it, and the relay
/// autopush on scmino starts and updates it by push. Swift also watches the
/// push tokens and uploads them to the relay, also while the app is closed.
/// Dart only does two things over the channel `hf_console/live_activity`:
///
/// - It gives Swift the address of the relay at each start (`setRelay`).
///   The relay runs on the broker computer, so the address is the broker
///   host of the settings on port [autopushPort]. That host works at home
///   and over Tailscale. Without a stored broker host it is the LAN address
///   of scmino from `station_hosts.dart`.
/// - It takes the URL of a tap on the card (`takeLaunchUrl`) at start, on
///   resume, and when Swift calls `urlPending`, and asks the console for the
///   page of the URL.
///
/// iOS only. Elsewhere, and in tests without the channel, it does nothing.
library;

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import '../store/station_hosts.dart';
import 'presence_reminder.dart' show consolePageRequest;

/// The port of the token endpoint of autopush (`autopush/deploy.sh`).
const autopushPort = 8097;

/// The host of the relay, the computer of autopush, when no broker host is
/// stored.
const autopushHost = 'scmino';

/// The pages that a card URL may open: `hfconsole://<page>`.
const _cardPages = {'75auto'};

/// Whether this build has the card: iOS, not the web.
bool get liveActivitySupported => !kIsWeb && defaultTargetPlatform == TargetPlatform.iOS;

/// The base URL of the relay for the stored broker [brokerHost].
String relayUrlFor(String? brokerHost) {
  final host = (brokerHost ?? '').trim();
  final h = host.isEmpty ? stationHosts[autopushHost]!.address : host;
  // An IPv6 address needs brackets in a URL.
  final bracketed = h.contains(':') && !h.startsWith('[') ? '[$h]' : h;
  return 'http://$bracketed:$autopushPort';
}

/// The console page of a card [url], or null for an unknown URL.
String? cardPageOf(String? url) {
  final uri = Uri.tryParse(url ?? '');
  if (uri == null || uri.scheme != 'hfconsole') return null;
  return _cardPages.contains(uri.host) ? uri.host : null;
}

class LiveActivityLink {
  LiveActivityLink({MethodChannel? channel})
      : _channel = channel ?? const MethodChannel('hf_console/live_activity');

  final MethodChannel _channel;

  /// Gives Swift the relay address for [brokerHost] and takes a pending tap
  /// URL. Call it once at start, after the settings are read.
  Future<void> start(String? brokerHost) async {
    _channel.setMethodCallHandler((call) async {
      if (call.method == 'urlPending') await takeLaunchUrl();
    });
    await _call('setRelay', relayUrlFor(brokerHost));
    await takeLaunchUrl();
  }

  /// Takes the URL of a tap on the card, if any, and asks the console for
  /// its page.
  Future<void> takeLaunchUrl() async {
    final page = cardPageOf(await _call<String>('takeLaunchUrl'));
    if (page != null) consolePageRequest.value = page;
  }

  /// Calls [method]; a missing native side gives null.
  Future<T?> _call<T>(String method, [Object? arg]) async {
    try {
      return await _channel.invokeMethod<T>(method, arg);
    } on MissingPluginException {
      return null;
    } on PlatformException catch (e) {
      debugPrint('live activity: $method failed: ${e.message}');
      return null;
    }
  }
}

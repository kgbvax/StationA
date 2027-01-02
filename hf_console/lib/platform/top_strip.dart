// top_strip.dart: the height of the strip that the console keeps free at the
// top of the kiosk tablet.
//
// In lock-task mode the Android status bar can appear over the app and stay
// there. Its window takes every touch in its area (59 px on the shack tablet),
// so taps on the page tabs got lost. Android reports such a bar as transient:
// it adds no padding to MediaQuery, and a SafeArea alone does not move the
// content. The native side (MainActivity, channel `hf_console/app`, method
// `topStrip`) therefore gives the height of the bar whether it shows or not.

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

const _channel = MethodChannel('hf_console/app');

/// The height to keep free in logical pixels. 0 outside kiosk mode, on other
/// platforms, and when the native side does not know the method.
Future<double> kioskTopStrip() async {
  if (kIsWeb || defaultTargetPlatform != TargetPlatform.android) return 0;
  try {
    return await _channel.invokeMethod<double>('topStrip') ?? 0;
  } on MissingPluginException {
    return 0;
  } on PlatformException {
    return 0;
  }
}

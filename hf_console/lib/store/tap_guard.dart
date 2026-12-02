/// RepeatTapGuard drops a tap on the same control that follows the previous tap
/// on it within [window]. It is a guard against phantom touches: on 2026-12-02
/// the shack tablet tapped the active 15 m band button by itself about once a
/// second while it charged, and each tap toggled the radio between CW and SSB.
///
/// The window counts from the previous tap, also from a dropped one, so a burst
/// of phantom taps stays dropped until the screen is quiet for [window]. A tap
/// on another control is never dropped.
class RepeatTapGuard {
  RepeatTapGuard({this.window = const Duration(milliseconds: 1500), DateTime Function()? now})
      : _now = now ?? DateTime.now;

  final Duration window;
  final DateTime Function() _now;
  String? _lastKey;
  DateTime? _lastAt;

  /// allow reports whether a tap on [key] goes through, and records it.
  bool allow(String key) {
    final now = _now();
    final repeat = key == _lastKey && _lastAt != null && now.difference(_lastAt!) < window;
    _lastKey = key;
    _lastAt = now;
    return !repeat;
  }
}

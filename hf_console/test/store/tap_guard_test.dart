import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/tap_guard.dart';

void main() {
  test('drops a repeat within the window, counted from the last tap', () {
    var now = DateTime.utc(2026, 12, 2);
    final g = RepeatTapGuard(now: () => now);
    expect(g.allow('15m'), isTrue);
    now = now.add(const Duration(milliseconds: 1000));
    expect(g.allow('15m'), isFalse);
    now = now.add(const Duration(milliseconds: 1000)); // 2 s after the first, 1 s after the dropped one
    expect(g.allow('15m'), isFalse);
    now = now.add(const Duration(milliseconds: 1500));
    expect(g.allow('15m'), isTrue);
  });

  test('another key always goes through', () {
    var now = DateTime.utc(2026, 12, 2);
    final g = RepeatTapGuard(now: () => now);
    expect(g.allow('15m'), isTrue);
    now = now.add(const Duration(milliseconds: 100));
    expect(g.allow('40m'), isTrue);
    now = now.add(const Duration(milliseconds: 100));
    expect(g.allow('15m'), isTrue);
  });
}

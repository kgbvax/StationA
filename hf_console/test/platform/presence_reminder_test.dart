import 'dart:async';

import 'package:clock/clock.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/platform/presence_reminder.dart';
import 'package:hf_console/store/auto_op.dart';
import 'package:hf_console/store/bus_store.dart';

import '../support/auto_op_fixtures.dart';
import '../support/fixtures.dart';

class _Notifier implements PresenceNotifier {
  final scheduled = <(DateTime, String)>[];
  int cancels = 0;
  bool granted = true;

  /// When set, ensurePermission waits for it: the open permission prompt.
  Completer<bool>? prompt;

  @override
  Future<bool> ensurePermission() async => prompt != null ? prompt!.future : granted;

  @override
  Future<void> schedule(DateTime at, String title, String body) async => scheduled.add((at, body));

  @override
  Future<void> cancel() async => cancels++;
}

final _t0 = DateTime.utc(2026, 11, 28, 12);

void main() {
  late BusStore store;
  late _Notifier n;
  late PresenceReminder r;
  var seq = 9000;

  /// A live /state of the busy document with [changes]: fresh data.
  void live(Map<String, dynamic> changes) {
    seq++;
    store.liveAutoOp({...busyAutoOpDoc(), ...changes, 'seq': seq});
    store.applyAutoOpBeat(stateSeq: seq, nowMs: busyNowMs, slotOffsetMs: 11000);
  }

  Future<void> run(Future<void> Function() body) => withClock(Clock.fixed(_t0), () async {
        store = BusStore()..markConnected(scheduleGraceNotify: false);
        store.seedAutoOp(busyAutoOpDoc());
        n = _Notifier();
        r = PresenceReminder(store: store, notifier: n)..setLead(const Duration(minutes: 5));
        await body();
        await Future<void>.delayed(Duration.zero);
        r.dispose();
      });

  // The busy document has 492 s of presence left.
  test('auto mode with fresh data schedules the lead before the end', () => run(() async {
        live({});
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled, hasLength(1));
        expect(n.scheduled.single.$1, _t0.add(const Duration(seconds: 492 - 300)));
        expect(n.scheduled.single.$2, contains('5 min'));
      }));

  test('the same view again schedules nothing new', () => run(() async {
        live({});
        live({});
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled, hasLength(1));
      }));

  test('a renewal moves the reminder', () => run(() async {
        live({});
        await Future<void>.delayed(Duration.zero);
        live({'presence_end_ms': busyNowMs + 900000});
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled, hasLength(2));
        expect(n.scheduled.last.$1, _t0.add(const Duration(seconds: 900 - 300)));
      }));

  test('with the lead passed, the reminder goes 1 min before the end', () => run(() async {
        live({'presence_end_ms': busyNowMs + 180000});
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled.single.$1, _t0.add(const Duration(seconds: 120)));
        expect(n.scheduled.single.$2, contains('1 min'));
      }));

  test('under 1 min left schedules nothing', () => run(() async {
        live({'presence_end_ms': busyNowMs + 30000});
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled, isEmpty);
      }));

  test('another mode cancels', () => run(() async {
        live({});
        live({
          'session': {...busyAutoOpDoc()['session'] as Map<String, dynamic>, 'mode': 'observe'},
        });
        expect(n.cancels, 1);
      }));

  test('the end of the session cancels', () => run(() async {
        live({});
        live({
          'session': {...busyAutoOpDoc()['session'] as Map<String, dynamic>, 'state': 'ended'},
        });
        expect(n.cancels, 1);
      }));

  test('75auto offline cancels', () => run(() async {
        live({});
        store.applyStatus(autoOpSlot, 'offline');
        expect(n.cancels, 1);
      }));

  test('a link down keeps the reminder', () => run(() async {
        live({});
        store.markDisconnected();
        expect(n.cancels, 0);
      }));

  test('off schedules nothing and cancels a scheduled one', () => run(() async {
        live({});
        await Future<void>.delayed(Duration.zero);
        r.setLead(null);
        expect(n.cancels, 1);
        live({'presence_end_ms': busyNowMs + 900000});
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled, hasLength(1));
      }));

  test('without permission nothing is scheduled', () => run(() async {
        n.granted = false;
        live({});
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled, isEmpty);
      }));

  test('a cancel while the permission prompt is open wins over the late schedule', () => run(() async {
        n.prompt = Completer<bool>();
        live({});
        // The operator stops the session while the prompt is still open.
        live({
          'session': {...busyAutoOpDoc()['session'] as Map<String, dynamic>, 'state': 'ended'},
        });
        n.prompt!.complete(true);
        await Future<void>.delayed(Duration.zero);
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled, isEmpty);
      }));

  test('a renewal while the permission prompt is open schedules only the newest end', () => run(() async {
        n.prompt = Completer<bool>();
        live({});
        live({'presence_end_ms': busyNowMs + 900000});
        n.prompt!.complete(true);
        await Future<void>.delayed(Duration.zero);
        await Future<void>.delayed(Duration.zero);
        expect(n.scheduled, hasLength(1));
        expect(n.scheduled.single.$1, _t0.add(const Duration(seconds: 900 - 300)));
      }));

  test('the stored lead', () {
    expect(presenceReminderLeadOf(null), const Duration(minutes: 5));
    expect(presenceReminderLeadOf('0'), isNull);
    expect(presenceReminderLeadOf('10'), const Duration(minutes: 10));
  });
}

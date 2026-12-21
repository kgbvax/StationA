/// The presence reminder: a local notification on the iPhone before the
/// operator presence time of 75auto ends.
///
/// In auto mode 75auto halts when its presence time ends
/// (`/state.presence_end_ms`). The 75AUTO page renews it with `touch`. The
/// phone is often locked or the app is in the background, so the page does
/// not see the time run out. This reminder schedules one local
/// notification at a configured time before the end (the lead), and a tap
/// on it opens the console on the 75AUTO page. It never sends a command.
///
/// Rules:
///
/// - A reminder is scheduled only while 75auto runs a live session in auto
///   mode, `/status` is not offline, and the data is fresh. The time comes
///   from the time of the view on bwpc (`now_ms`, moved on by the local
///   clock), never from a comparison of the `ts` of bwpc with the phone
///   clock.
/// - A new `presence_end_ms` (a renewal) moves the reminder. A change to
///   another mode, the end of the session, a replay or 75auto offline
///   cancel it. Stale data and a link down keep it: that is the case of a
///   locked phone.
/// - When the lead time already passed, the reminder goes 1 min before the
///   end. With less than that left, there is no reminder.
/// - The phone sees only the last state that it received. A renewal from
///   another device while the phone sleeps is not seen, so the reminder
///   can come too early.
/// - iOS only. The Android tablet keeps the console in front in kiosk mode.
library;

import 'package:clock/clock.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_local_notifications/flutter_local_notifications.dart';
import 'package:timezone/timezone.dart' as tz;

import '../store/auto_op.dart';
import '../store/bus_store.dart';
import '../ui/auto/auto_live.dart';
import '../ui/auto/presence_card.dart';

/// The storage key of the lead in whole minutes. `0` is off.
const presenceReminderStorageKey = 'presence_reminder_min';

/// The leads that the settings sheet offers, in minutes. `0` is off.
const presenceReminderChoices = [0, 2, 5, 10];

/// The lead without a stored value.
const presenceReminderDefaultMin = 5;

/// The second chance when the lead time already passed.
const presenceReminderLastLead = Duration(minutes: 1);

/// A reminder closer than this to now is not scheduled.
const _minAhead = Duration(seconds: 5);

/// Whether this build has the reminder: iOS, not the web.
bool get presenceReminderSupported => !kIsWeb && defaultTargetPlatform == TargetPlatform.iOS;

/// The lead for a stored [text]. Null for off.
Duration? presenceReminderLeadOf(String? text) {
  final m = int.tryParse(text ?? '') ?? presenceReminderDefaultMin;
  return m <= 0 ? null : Duration(minutes: m);
}

/// Asked by the console to show a page, for example after a tap on the
/// reminder. The console takes the value and sets it back to null.
final consolePageRequest = ValueNotifier<String?>(null);

/// Schedules and cancels the one notification of the reminder.
abstract class PresenceNotifier {
  /// Asks the operator once for permission. True when notifications may
  /// show.
  Future<bool> ensurePermission();

  /// Schedules the notification at [at] on the local clock, in place of a
  /// scheduled one.
  Future<void> schedule(DateTime at, String title, String body);

  Future<void> cancel();
}

/// The [PresenceNotifier] of iOS, on flutter_local_notifications.
class LocalPresenceNotifier implements PresenceNotifier {
  static const _id = 7501;
  final _plugin = FlutterLocalNotificationsPlugin();
  Future<void>? _init;
  bool? _granted;

  /// Initializes the plugin. A tap on a notification, also one that
  /// started the app, asks the console for the 75AUTO page.
  Future<void> init() => _init ??= _doInit();

  Future<void> _doInit() async {
    await _plugin.initialize(
      const InitializationSettings(
        iOS: DarwinInitializationSettings(
          requestAlertPermission: false,
          requestBadgePermission: false,
          requestSoundPermission: false,
        ),
      ),
      onDidReceiveNotificationResponse: (_) => consolePageRequest.value = '75auto',
    );
    final launch = await _plugin.getNotificationAppLaunchDetails();
    if (launch?.didNotificationLaunchApp == true) consolePageRequest.value = '75auto';
  }

  @override
  Future<bool> ensurePermission() async {
    await init();
    if (_granted != null) return _granted!;
    final ios = _plugin.resolvePlatformSpecificImplementation<IOSFlutterLocalNotificationsPlugin>();
    _granted = await ios?.requestPermissions(alert: true, sound: true) ?? false;
    return _granted!;
  }

  @override
  Future<void> schedule(DateTime at, String title, String body) async {
    await init();
    await _plugin.zonedSchedule(
      _id,
      title,
      body,
      // UTC needs no time zone data: the instant is what counts.
      tz.TZDateTime.from(at.toUtc(), tz.UTC),
      const NotificationDetails(
        iOS: DarwinNotificationDetails(
          presentAlert: true,
          presentBanner: true,
          presentSound: true,
        ),
      ),
      androidScheduleMode: AndroidScheduleMode.inexactAllowWhileIdle,
      payload: '75auto',
    );
  }

  @override
  Future<void> cancel() async {
    await init();
    await _plugin.cancel(_id);
  }
}

/// Follows the 75auto slot in [store] and keeps the one reminder in step.
class PresenceReminder {
  final BusStore store;
  final PresenceNotifier notifier;
  Duration? _lead;

  /// The presence end and the lead of the last decision, so a repeat of the
  /// same view does not schedule again.
  int? _decidedEnd;
  Duration? _decidedLead;
  bool _scheduled = false;
  bool _disposed = false;

  /// Moves on with every schedule and cancel decision. A schedule that
  /// waited (for the permission prompt, for example) goes on only while
  /// its decision is still the newest one.
  int _gen = 0;

  PresenceReminder({required this.store, required this.notifier}) {
    store.addListener(update);
  }

  Duration? get lead => _lead;

  /// Sets the lead. Null turns the reminder off.
  void setLead(Duration? lead) {
    _lead = lead;
    update();
  }

  void dispose() {
    _disposed = true;
    store.removeListener(update);
  }

  /// Takes a new view of the store. Public for the tests.
  void update() {
    if (_disposed) return;
    final lead = _lead;
    final view = store.autoOp;
    final session = view?.session;
    final active = lead != null &&
        session?.mode == 'auto' &&
        session?.state == 'running' &&
        session?.source != 'replay' &&
        store.slots[autoOpSlot]?.status != 'offline';
    if (!active) {
      _clear();
      return;
    }
    final now = clock.now();
    final live = autoLiveOf(store, now);
    // Stale data or a link down keep what is scheduled.
    if (!live.live) return;
    final left = presenceLeftMs(view, live);
    final end = view?.presenceEndMs;
    if (left == null || end == null) return;
    if (end == _decidedEnd && lead == _decidedLead) return;
    _decidedEnd = end;
    _decidedLead = lead;

    final leftD = Duration(milliseconds: left);
    var before = lead;
    var at = now.add(leftD - before);
    if (at.isBefore(now.add(_minAhead))) {
      before = presenceReminderLastLead;
      at = now.add(leftD - before);
    }
    if (at.isBefore(now.add(_minAhead))) {
      if (_scheduled) {
        _gen++;
        _scheduled = false;
        notifier.cancel();
      }
      return;
    }
    _scheduled = true;
    _schedule(++_gen, at, before);
  }

  Future<void> _schedule(int gen, DateTime at, Duration before) async {
    if (!await notifier.ensurePermission() || _disposed || gen != _gen) return;
    final min = before.inMinutes;
    await notifier.schedule(
      at,
      '75AUTO presence',
      'The presence time ends in $min min. Open the console and tap RENEW PRESENCE, or 75auto halts.',
    );
    // A cancel decided while the schedule was on its way can reach the
    // plugin first. Cancel again so the late schedule does not stay.
    if (gen != _gen && !_scheduled) await notifier.cancel();
  }

  void _clear() {
    _decidedEnd = null;
    _decidedLead = null;
    _gen++;
    if (!_scheduled) return;
    _scheduled = false;
    notifier.cancel();
  }
}

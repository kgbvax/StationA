import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:provider/provider.dart';
import 'platform/presence_reminder.dart';
import 'platform/top_strip.dart';
import 'store/bus_store.dart';
import 'store/credential_store.dart';
import 'store/dvk_auto_repeat.dart';
import 'mqtt/mqtt_service.dart';
import 'dxspot/dxspot_service.dart';
import 'vhfcam/vhfcam_service.dart';
import 'ui/theme.dart';
import 'ui/screens/console_screen.dart';
import 'ui/widgets/settings_sheet.dart';
import 'ui/screens/startup_splash.dart';

/// Bound on the first broker-connect wait shown on the splash. After it
/// expires the console takes over with its offline indicator; the MQTT
/// service keeps retrying in the background regardless.
const _connectWaitBudget = Duration(seconds: 20);

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  if (!kIsWeb) {
    // Allow all orientations; the console layout adapts via LayoutBuilder
    // (phones stack vertically, tablets stay side-by-side). immersiveSticky
    // is an Android-only full-screen mode (no-op on iOS/desktop).
    SystemChrome.setPreferredOrientations(DeviceOrientation.values);
    SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
  }
  runApp(const HfConsoleApp());
}

class HfConsoleApp extends StatelessWidget {
  const HfConsoleApp({super.key});

  @override
  Widget build(BuildContext context) {
    return const _AppRoot();
  }
}

class _AppRoot extends StatefulWidget {
  const _AppRoot();

  @override
  State<_AppRoot> createState() => _AppRootState();
}

class _AppRootState extends State<_AppRoot> with WidgetsBindingObserver {
  final _storage = CredentialStore();
  // One store notification per frame, not per bus message (BusStore._notifyBus).
  final _store = BusStore(coalesceNotify: true);
  late final MqttService _mqtt;
  late final DvkAutoRepeat _dvkAuto;
  final _dxSpot = DxSpotService();
  final _vhfcam = VhfcamService();
  // The presence reminder of 75auto: iOS only, null elsewhere.
  PresenceReminder? _reminder;
  bool _ready = false;
  // Kept free at the top in kiosk mode (platform/top_strip.dart).
  double _topStrip = 0;
  // The navigator of the MaterialApp, so the boot can open the settings sheet
  // over the console when no broker login is stored.
  final _navigatorKey = GlobalKey<NavigatorState>();
  String? _bootHost;
  int? _bootPort;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _mqtt = MqttService(_store);
    // Owned here, not by DvkPanel: a running auto-repeat loop must survive the
    // panel being rebuilt on a phone <-> tablet layout switch.
    _dvkAuto = DvkAutoRepeat(_store, _mqtt);
    if (presenceReminderSupported) {
      final notifier = LocalPresenceNotifier();
      notifier.init();
      _reminder = PresenceReminder(store: _store, notifier: notifier);
    }
    _store.addListener(_onBusStoreUpdate);
    _enforceFullScreen();
    _updateTopStrip();
    _tryAutoConnect();
  }

  Future<void> _updateTopStrip() async {
    final strip = await kioskTopStrip();
    if (mounted && strip != _topStrip) setState(() => _topStrip = strip);
  }

  // MQTT-session recovery. Display-off/doze freezes Dart timers and kills
  // the broker-side session, but the app-side socket can survive half-open
  // still reporting 'connected' — so resume must actively probe/rebuild the
  // link, and pause should tear it down cleanly. inactive/hidden are
  // transient (notification shade, app switcher) and ignored.
  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    switch (state) {
      case AppLifecycleState.resumed:
        _mqtt.onAppResumed();
        _updateTopStrip();
      case AppLifecycleState.paused:
        _mqtt.onAppPaused();
      case AppLifecycleState.inactive:
      case AppLifecycleState.hidden:
      case AppLifecycleState.detached:
        break;
    }
  }

  void _onBusStoreUpdate() {
    // Drive the DX-spot SNR filter from the live mode of the radio the visible
    // map belongs to (HF rig, or the IC-9700 on UHF/CAM). Defaults to SSB
    // threshold when the radio is in a phone/data mode, switches to CW in cw,
    // and disables gating when no mode is known.
    final mode = _store.stateValueAs<String>(_dxSpot.modeRadio, 'mode');
    _dxSpot.setMode(mode);
  }

  void _enforceFullScreen() {
    if (!kIsWeb) {
      SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
    }
  }

  Future<void> _tryAutoConnect() async {
    await _storage.seedFromBuild();
    final values = await _storage.readAll();
    final host = values['mqtt_host'];
    final port = int.tryParse(values['mqtt_port'] ?? '');
    final user = values['mqtt_user'];
    final pass = values['mqtt_password'];
    // DX-spot overlay is independent of the broker; start it whenever a station
    // locator is configured (DxSpotService.start() no-ops without one).
    _dxSpot.configure(
      baseUrl: values['horstreporter_base_url'],
      locator: values['station_locator'],
      callsign: values['station_callsign'],
    );
    _dxSpot.start();
    // The antenna-cam feed is bus-independent (plain HTTP to the preview
    // server); start its poll loop with the stored base URL, like the DX
    // overlay above.
    _vhfcam.configure(baseUrl: values['vhfcam_base_url'] ?? '');
    _vhfcam.start();
    _reminder?.setLead(presenceReminderLeadOf(values[presenceReminderStorageKey]));
    final hasLogin = host != null && port != null && user != null && pass != null && pass.isNotEmpty;
    if (hasLogin) {
      _bootHost = host;
      _bootPort = port;
      try {
        await _connect(host, port, user, pass).timeout(_connectWaitBudget);
      } catch (_) {
        // offline start is allowed; the indicator and faults bar show the state
      }
    }
    _showReady(openSettings: !hasLogin);
  }

  /// Shows the console. Without a stored broker login the settings sheet
  /// opens over it: there is one settings sheet, no separate setup screen.
  void _showReady({required bool openSettings}) {
    if (!mounted || _ready) return;
    setState(() => _ready = true);
    if (!openSettings) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      final ctx = _navigatorKey.currentContext;
      if (ctx != null) showSettingsSheet(ctx);
    });
  }

  Future<void> _connect(String host, int port, String username, String password) async {
    await _mqtt.connect(
      host: host,
      port: port,
      username: username,
      password: password,
      clientId: 'hf-console-${DateTime.now().millisecondsSinceEpoch}',
    );
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _store.removeListener(_onBusStoreUpdate);
    _dxSpot.dispose();
    _vhfcam.dispose();
    _dvkAuto.dispose();
    _reminder?.dispose();
    _mqtt.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return MultiProvider(
      providers: [
        ChangeNotifierProvider<BusStore>.value(value: _store),
        ChangeNotifierProvider<DxSpotService>.value(value: _dxSpot),
        ChangeNotifierProvider<VhfcamService>.value(value: _vhfcam),
        ChangeNotifierProvider<DvkAutoRepeat>.value(value: _dvkAuto),
        Provider<MqttService>.value(value: _mqtt),
        Provider<PresenceReminder?>.value(value: _reminder),
      ],
      child: ValueListenableBuilder<AppColorScheme>(
        valueListenable: AppTheme.notifier,
        builder: (context, scheme, _) {
          return MaterialApp(
            navigatorKey: _navigatorKey,
            debugShowCheckedModeBanner: false,
            title: 'Bauwagen',
            theme: ThemeData.dark().copyWith(
              scaffoldBackgroundColor: AppTheme.page,
              textTheme: ThemeData.dark().textTheme.apply(
                fontFamily: 'IBMPlexSans',
                bodyColor: AppTheme.txt,
                displayColor: AppTheme.txt,
              ),
            ),
            home: _ready
                // Top inset only: in kiosk lock-task mode the status bar
                // (LOCK_TASK_FEATURE_SYSTEM_INFO) takes every touch in the
                // top strip, which swallowed taps on the tab row. A
                // transient bar adds no padding, so the strip is a minimum
                // that stays free whether the bar shows or not.
                ? Scaffold(
                    body: SafeArea(
                      left: false,
                      right: false,
                      bottom: false,
                      minimum: EdgeInsets.only(top: _topStrip),
                      child: const ConsoleScreen(),
                    ),
                  )
                : StartupSplash(
                    host: _bootHost,
                    port: _bootPort,
                    waitSeconds: _bootHost == null ? null : _connectWaitBudget.inSeconds,
                    onWaitExpired: () {
                      // The countdown only runs when broker credentials exist,
                      // so expiry means "show the console with its offline
                      // indicator".
                      _showReady(openSettings: false);
                    },
                  ),
          );
        },
      ),
    );
  }
}

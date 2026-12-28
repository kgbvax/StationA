import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:provider/provider.dart';
import '../../dxspot/dxspot_service.dart';
import '../../store/bus_store.dart';
import '../../store/dvk_auto_repeat.dart';
import '../../mqtt/mqtt_service.dart';
import '../../store/wiring.dart';
import '../theme.dart';
import '../widgets/dx_map_container.dart';
import '../widgets/pa_panel.dart';
import '../widgets/tuner_panel.dart';
import '../widgets/ultrabeam_panel.dart';
import '../widgets/dvk_panel.dart';
import '../widgets/trx_panel.dart';
import '../widgets/antenna_panel.dart';
import '../widgets/ant_mode_panel.dart';
import '../widgets/power_panel.dart';
import '../widgets/rotator_presets_bar.dart';
import '../widgets/sat_rotator_panel.dart';
import '../widgets/uhf_radio_panel.dart';
import '../widgets/pol_ctrl_panel.dart';
import '../widgets/cam_feed_panel.dart';
import '../widgets/cam_radio_controls.dart';
import '../widgets/cam_record_controls.dart';
import '../widgets/faults_bar.dart';
import '../widgets/station_schematic.dart';
import '../widgets/stepped_pulse.dart';
import '../widgets/settings_sheet.dart';
import '../../platform/presence_reminder.dart' show consolePageRequest;
import '../auto/auto_page.dart';

// The DX-spot subscription follows the active page: the UHF and CAM maps
// (both read the VHF array) show 6m/2m/70cm only, the HF compass the HF
// bands only (no 13cm/3cm QO-100 satellite links or VHF paths, which say
// nothing about HF propagation). Station draws no map on tablets (the
// schematic takes its pane) and keeps the HF set, so going back to HF needs
// no re-dial. horstreporter drops every other band
// server-side (`enabled_bands` stream parameter) — the device never
// downloads them.
const Set<String> _vhfBands = {'6m', '2m', '70cm'};
const Set<String> _hfBands = {
  '160m', '80m', '60m', '40m', '30m', '20m', '17m', '15m', '12m', '10m',
};

@visibleForTesting
Set<String> dxBandsForPage(String page) =>
    (page == 'uhf' || page == 'cam') ? _vhfBands : _hfBands;

/// The radio whose mode sets the map's SNR gate: VHF spots follow the
/// IC-9700, not whatever mode the HF rig happens to be in.
@visibleForTesting
String dxModeRadioForPage(String page) => (page == 'uhf' || page == 'cam')
    ? DxSpotService.uhfRadioSlot
    : DxSpotService.hfRadioSlot;

class ConsoleScreen extends StatefulWidget {
  const ConsoleScreen({super.key});

  @override
  State<ConsoleScreen> createState() => _ConsoleScreenState();
}

/// The key of the page that the console showed last. The console opens on
/// it again.
const consolePageKey = 'console_page';

/// The pages of the page nav, the values of [consolePageKey].
const consolePages = {'station', 'hf', 'uhf', 'cam', '75auto'};

class _ConsoleScreenState extends State<ConsoleScreen> {
  String _page = 'hf';

  /// True once a page request or a tap chose the page, so the restore of
  /// the last page does not override it.
  bool _pageChosen = false;

  @override
  void initState() {
    super.initState();
    // A tap on the presence reminder asks for the 75AUTO page, also one
    // that started the app before this screen existed.
    consolePageRequest.addListener(_onPageRequest);
    WidgetsBinding.instance.addPostFrameCallback((_) => _onPageRequest());
    _restorePage();
    // The feed starts before the console exists; narrow it to the opening
    // page's bands (a no-op re-dial when already narrowed).
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) context.read<DxSpotService>().setBands(dxBandsForPage(_page));
    });
  }

  @override
  void dispose() {
    consolePageRequest.removeListener(_onPageRequest);
    super.dispose();
  }

  void _onPageRequest() {
    final page = consolePageRequest.value;
    if (page == null || !mounted) return;
    consolePageRequest.value = null;
    if (page != _page) _setPage(page);
  }

  /// Opens the page that the console showed last.
  Future<void> _restorePage() async {
    String? page;
    try {
      page = (await SharedPreferences.getInstance()).getString(consolePageKey);
    } catch (_) {
      return;
    }
    if (!mounted || _pageChosen || page == null || page == _page || !consolePages.contains(page)) return;
    _setPage(page, chosen: false);
  }

  void _setPage(String page, {bool chosen = true}) {
    if (chosen) {
      _pageChosen = true;
      SharedPreferences.getInstance().then((p) => p.setString(consolePageKey, page)).catchError((_) => false);
    }
    setState(() => _page = page);
    // The DVK keyer (keys, armed loop and STOP) lives on the HF page only. An
    // armed auto-repeat loop would go on keying the FLEX with nothing on the
    // new page to show or stop it, so leaving HF pauses it (cuts its own
    // message off). It stays armed: back on HF, a tap resumes it.
    if (page != 'hf') context.read<DvkAutoRepeat>().pause(stopPlayback: true);
    final dx = context.read<DxSpotService>();
    // The SNR gate follows the radio of the page; the band set re-dials.
    dx.modeRadio = dxModeRadioForPage(page);
    dx.setMode(context.read<BusStore>().stateValueAs<String>(dx.modeRadio, 'mode'));
    dx.setBands(dxBandsForPage(page));
  }

  @override
  Widget build(BuildContext context) {
    // Panels read AppTheme's static tokens directly, so a scheme change (made
    // in the settings dialog) must rebuild the whole screen; the key below
    // also resets page state that caches colours.
    return ValueListenableBuilder<AppColorScheme>(
      valueListenable: AppTheme.notifier,
      builder: (context, _, _) => _build(context),
    );
  }

  Widget _build(BuildContext context) {
    return Container(
      color: AppTheme.page,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          const LinkStatusBanner(),
          const SplitBandBanner(),
          Expanded(
            key: ValueKey(AppTheme.selected),
            child: _PageContent(
              page: _page,
              onSelect: _setPage,
            ),
          ),
        ],
      ),
    );
  }
}

/// Full-width warning strip shown while the MQTT link is down. Everything on
/// screen is stale retained state and every publish is dropped — that has to
/// be unmissable, not a tiny dot in the top bar. The copy promises only what
/// is true: taps are not gated panel-by-panel, commands are simply lost.
class LinkStatusBanner extends StatelessWidget {
  const LinkStatusBanner({super.key});

  @override
  Widget build(BuildContext context) {
    final mqtt = context.read<MqttService>();
    return ValueListenableBuilder<bool>(
      valueListenable: mqtt.connected,
      builder: (context, connected, _) {
        if (connected) return const SizedBox.shrink();
        return Container(
          color: AppTheme.blend(AppTheme.red, 0.18),
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
          child: Text(
            'LINK DOWN — DATA STALE · COMMANDS NOT DELIVERED',
            textAlign: TextAlign.center,
            style: AppTheme.mono(13, color: AppTheme.red, weight: FontWeight.w700, letterSpacing: 0.14),
          ),
        );
      },
    );
  }
}

/// Full-width amber strip while the radio is in a cross-band split: VFO A
/// (slice A, where the operator listens and where the logger's spot click
/// landed) sits on one band, the TX slice on another. The antenna chain
/// follows the TX slice, so RF is not at risk — the next key-up simply goes
/// out on the other band. Informational by design: cross-band is legal and
/// has legitimate uses (60 m cross-band, a second slice for monitoring), so
/// nothing is blocked here; the fix is split-off in SmartSDR or the logger.
///
/// The strip flashes: a smooth swing between a solid amber bar with dark
/// text and the dim amber tint with amber text, never a hard on/off and never
/// invisible, so a cross-band split is hard to overlook mid-contest. A solid
/// amber edge top and bottom stays put through the swing. It flashes even
/// under reduce-motion: the swing is a color change in place, nothing moves,
/// and Chrome can report reduce-motion while macOS has it off (seen
/// 2026-11-13), which held the warning still. The swing repeats forever, so
/// widget tests must use plain `pump`s and dispose the strip.
class SplitBandBanner extends StatefulWidget {
  const SplitBandBanner({super.key});

  /// Frequency as kHz with one decimal (`18100.0`), the contest-logger form.
  /// Integer math: `(hz / 1000).toStringAsFixed(1)` rounds 14105.05 down to
  /// `14105.0` (binary float), integer tenths round half up.
  static String kHz(int? hz) {
    if (hz == null) return '';
    final tenths = (hz + 50) ~/ 100;
    return '${tenths ~/ 10}.${tenths % 10}';
  }

  /// The strip's text for [s].
  static String text(SplitState s) {
    final rx = [s.rxBand, kHz(s.rxFreqHz)].where((p) => p.isNotEmpty).join(' ');
    final tx = [s.txBand, kHz(s.txFreqHz)].where((p) => p.isNotEmpty).join(' ');
    return 'SPLIT CROSS-BAND — RX $rx · TX $tx — TRANSMIT GOES OUT ON ${s.txBand}';
  }

  @override
  State<SplitBandBanner> createState() => _SplitBandBannerState();
}

class _SplitBandBannerState extends State<SplitBandBanner> {
  // Timer-stepped, not a vsync controller: the strip can stay up for a whole
  // session, and a vsync swing redraws the full frame at the display rate.
  final SteppedPulse _flash = SteppedPulse(halfPeriod: const Duration(milliseconds: 600));

  /// Background alpha at the dim end of the swing; the full end is solid.
  static const _dimAlpha = 0.18;

  @override
  void dispose() {
    _flash.dispose();
    super.dispose();
  }

  Widget _strip(SplitState split, double t) {
    final amber = AppTheme.amber;
    final dim = AppTheme.blend(amber, _dimAlpha);
    return Container(
      key: const ValueKey('split-band-banner'),
      decoration: BoxDecoration(
        color: Color.lerp(dim, amber, t),
        border: Border.symmetric(horizontal: BorderSide(color: amber, width: 2)),
      ),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
      child: Text(
        SplitBandBanner.text(split),
        textAlign: TextAlign.center,
        style: AppTheme.mono(
          15,
          color: Color.lerp(amber, AppTheme.activeButtonText, t),
          weight: FontWeight.w800,
          letterSpacing: 0.14,
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final split = context.select<BusStore, SplitState?>((s) => s.splitCrossBand);
    if (split == null) {
      _flash.stop();
      return const SizedBox.shrink();
    }
    _flash.start();
    return RepaintBoundary(
      child: AnimatedBuilder(
        key: const ValueKey('split-band-flash'),
        animation: _flash,
        builder: (context, _) => _strip(split, _flash.value),
      ),
    );
  }
}

class _PageContent extends StatelessWidget {
  final String page;
  final ValueChanged<String> onSelect;

  const _PageContent({
    required this.page,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context) {
    final schemeKey = ValueKey(AppTheme.selected);
    switch (page) {
      case 'station':
        return _StationPage(key: schemeKey, onSelect: onSelect);
      case 'uhf':
        return _UhfPage(key: schemeKey, onSelect: onSelect);
      case 'cam':
        return _CamPage(key: schemeKey, onSelect: onSelect);
      case '75auto':
        // On a tablet the other pages put the page tabs at the top of the
        // right rail. The 75AUTO bar puts them in a block of the same width
        // at the right, so they do not move when the page changes.
        final tablet = MediaQuery.of(context).size.shortestSide >= 600;
        return LayoutBuilder(
          builder: (context, c) => AutoPage(
            key: schemeKey,
            topBar: (trailing) => tablet && trailing != null
                ? _SplitTopBar(
                    status: trailing,
                    railWidth: _TabletShell.rightWidth(c.biggest),
                    bar: _PageTopBar(page: '75auto', onSelect: onSelect, rf: false),
                  )
                : _PageTopBar(page: '75auto', onSelect: onSelect, trailing: trailing, rf: false),
          ),
        );
      case 'hf':
      default:
        return _HfPage(key: schemeKey, onSelect: onSelect);
    }
  }
}

class _HfPage extends StatelessWidget {
  final ValueChanged<String> onSelect;

  const _HfPage({
    super.key,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context) {
    // Canonical iOS tablet/phone split: phones (shortestSide < 600) get a
    // single vertical scroll of every panel for full feature parity on a
    // small screen; tablets share the two-column shell with the UHF and
    // Station pages (see _TabletShell) so nothing moves on a page switch.
    //
    // On both, the DVK keys sit at the bottom left: the most-pressed keys of
    // a CQ run, where the hand rests — pinned, never scrolled away.
    final isPhone = MediaQuery.of(context).size.shortestSide < 600;

    if (isPhone) {
      return Container(
        color: AppTheme.page,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            _PageTopBar(page: 'hf', onSelect: onSelect),
            Expanded(
              // The map is the first item of the scroll column, so it moves
              // away with the panels and the controls get the whole screen.
              child: SingleChildScrollView(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    _PhoneMap(child: const DxMapContainer(showPresets: false)),
                    const UltrabeamPanel(),
                    const AntennaPanel(),
                    const RotatorPresetsBar(),
                    const PaPanel(),
                    const TunerPanel(),
                    const TrxPanel(),
                    const FaultsBar(),
                  ],
                ),
              ),
            ),
            // Pinned under the scroll column: the thumb finds the keys at
            // the bottom edge wherever the column is scrolled.
            const DvkPanel(),
          ],
        ),
      );
    }

    return _TabletShell(
      page: 'hf',
      onSelect: onSelect,
      rotator: hfRotator,
      // The DVK keyer closes the left pane: bottom-left corner of the
      // tablet. The antenna mode (NORMAL/STORM/MAINT.) lives on the Station
      // page — it is set rarely; its lock and storm suggestion still reach
      // this page through the faults list and the panels' own lock state.
      leftUnderMap: const [UltrabeamPanel(), AntennaPanel(), DvkPanel()],
      rightChildren: const [
        PaPanel(),
        TunerPanel(),
        TrxPanel(),
      ],
    );
  }
}

/// Shared tablet skeleton for all three pages: left pane = the DX map with
/// optional panels pinned below it, right rail = top bar (page/scheme
/// toggles), a scrolling panel column, and the faults bar — identical
/// geometry on every page. Deliberate: a page switch must not move the
/// toggles under the operator's hand, so the shell — not the page — owns the
/// split (same compact-breakpoint fractions the HF page used to compute).
/// Height the tablet rail keeps for the fault list: header plus three rows.
const double _faultsMinHeight = 140;

class _TabletShell extends StatelessWidget {
  final String page;
  final ValueChanged<String> onSelect;

  /// Which rotator the left pane's compass dial reads: the HF rotator on the
  /// HF page, the VHF az-rotator on the UHF page, none on Station (no map).
  final RotatorSurface? rotator;

  /// Replaces the map in the left pane (Station: the station schematic).
  final Widget? leftPane;

  /// The left pane shows the VHF/UHF map module ([DxMapContainer.vhf]:
  /// Mercator only, UHF beam, tap-to-aim, STOP) instead of the HF map.
  final bool vhfMap;

  /// Panels pinned under the map in the left pane (HF: ultrabeam, antenna,
  /// DVK keyer).
  final List<Widget> leftUnderMap;

  /// Optional content pinned ABOVE the map in the left pane (CAM: the video
  /// feed) — the map keeps whatever height is left below it. The chrome stays
  /// put either way; only the left pane's split changes on that page.
  final Widget? leftTop;

  /// Panels scrolled in the right rail below the top bar.
  final List<Widget> rightChildren;

  /// The fault list takes all the space under [rightChildren] and shows
  /// every row (Station page), instead of the 3-row strip at the bottom.
  final bool expandFaults;

  /// The width of the right rail for a page area of [area]. The top bar of
  /// the 75AUTO page puts its page tabs in a block of this width, so they
  /// stand where the rail puts them on the other pages.
  static double rightWidth(Size area) {
    final isCompact = area.width < 1200 || area.height < 720;
    return math.max(isCompact ? 320.0 : 420.0, area.width * (isCompact ? 0.48 : 0.44));
  }

  const _TabletShell({
    required this.page,
    required this.onSelect,
    required this.rotator,
    this.leftPane,
    this.vhfMap = false,
    this.leftTop,
    this.leftUnderMap = const [],
    required this.rightChildren,
    this.expandFaults = false,
  });

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(
      builder: (context, constraints) {
        final isCompact = constraints.maxWidth < 1200 || constraints.maxHeight < 720;
        final rightFraction = isCompact ? 0.48 : 0.44;
        final rightMinWidth = isCompact ? 320.0 : 420.0;
        // Keep in step with [rightWidth], which the 75AUTO bar uses.
        assert(rightWidth(constraints.biggest) == math.max(rightMinWidth, constraints.maxWidth * rightFraction));

        return Row(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Expanded(
              child: Container(
                decoration: AppTheme.paneDecoration(),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    if (leftTop != null) leftTop!,
                    Expanded(
                      child: Container(
                        decoration: BoxDecoration(
                          color: AppTheme.pane,
                          border: Border(bottom: BorderSide(color: AppTheme.cardLine)),
                        ),
                        // Tablet: direction presets live on the map's right
                        // edge (above the +/- zoom stepper) — the column no
                        // longer spends a footer row on them.
                        child: leftPane ??
                            (vhfMap ? const DxMapContainer.vhf() : DxMapContainer(rotator: rotator)),
                      ),
                    ),
                    ...leftUnderMap,
                  ],
                ),
              ),
            ),
            ConstrainedBox(
              constraints: BoxConstraints(minWidth: rightMinWidth),
              child: Container(
                width: constraints.maxWidth * rightFraction,
                decoration: BoxDecoration(
                  color: AppTheme.pane,
                  border: Border(left: BorderSide(color: AppTheme.cardLine)),
                ),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    _PageTopBar(page: page, onSelect: onSelect),
                    if (expandFaults) ...[
                      ...rightChildren,
                      const Expanded(child: FaultsBar(expanded: true)),
                    ] else
                      // Cards at their natural height; the fault list takes
                      // whatever is left instead of a fixed three-row strip
                      // under a band of empty rail. The cards scroll only
                      // when they would squeeze the faults below three rows.
                      Expanded(
                        child: LayoutBuilder(
                          builder: (context, rail) => Column(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: [
                              ConstrainedBox(
                                constraints: BoxConstraints(
                                  maxHeight: math.max(0, rail.maxHeight - _faultsMinHeight),
                                ),
                                child: SingleChildScrollView(
                                  child: Column(
                                    crossAxisAlignment: CrossAxisAlignment.stretch,
                                    children: rightChildren,
                                  ),
                                ),
                              ),
                              const Expanded(child: FaultsBar(expanded: true)),
                            ],
                          ),
                        ),
                      ),
                  ],
                ),
              ),
            ),
          ],
        );
      },
    );
  }
}

class _StationPage extends StatelessWidget {
  final ValueChanged<String> onSelect;

  const _StationPage({
    super.key,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context) {
    // Phones scroll a single column (same as HF); tablets share the
    // two-column shell so the top bar never moves between pages.
    final isPhone = MediaQuery.of(context).size.shortestSide < 600;

    if (isPhone) {
      return Container(
        color: AppTheme.page,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            _PageTopBar(page: 'station', onSelect: onSelect),
            Expanded(
              child: SingleChildScrollView(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: const [
                    PowerPanel(),
                    AntModePanel(),
                    SizedBox(height: 12),
                    FaultsBar(),
                  ],
                ),
              ),
            ),
          ],
        ),
      );
    }

    return _TabletShell(
      page: 'station',
      onSelect: onSelect,
      // Station page = station health: no map — the left pane is the
      // station schematic (power path, RF chains, hosts). The split stays so
      // the top-bar toggles don't move. Phones keep the power card + faults
      // column — the sheet is too dense there.
      rotator: null,
      leftPane: const StationSchematic(),
      // Antenna mode (NORMAL/STORM/MAINT.) is a station-level setting, made
      // rarely — here, not on the HF page, where the DVK keys took its room.
      rightChildren: const [
        PowerPanel(),
        AntModePanel(),
      ],
      // Station page = station health: the space under the cards goes to
      // the full fault list.
      expandFaults: true,
    );
  }
}

class _UhfPage extends StatelessWidget {
  final ValueChanged<String> onSelect;

  const _UhfPage({
    super.key,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context) {
    // Panel order follows the slot docs (U8): the IC-9700 radio (U7) leads —
    // the operating object the rotators and polarization exist to serve —
    // with the sat-ops rotator surface (U8) and the Tier-2 X-Quad
    // polarization control (U11) below. The map dial reads the VHF array
    // azimuth (muehle/uhf/az-rotator) here, not the HF rotator; aims go out
    // as goto on the sat-bridge contract. Phones scroll that single column;
    // tablets share the two-column shell (map left, panels right) so the
    // top bar never moves between pages.
    final isPhone = MediaQuery.of(context).size.shortestSide < 600;

    if (isPhone) {
      return Container(
        color: AppTheme.page,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            _PageTopBar(page: 'uhf', onSelect: onSelect),
            Expanded(
              child: SingleChildScrollView(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    _PhoneMap(child: const DxMapContainer.vhf(showPresets: false)),
                    const UhfRadioPanel(),
                    const SizedBox(height: 12),
                    const SatRotatorPanel(),
                    const SizedBox(height: 12),
                    const PolCtrlPanel(),
                    const SizedBox(height: 40),
                    const FaultsBar(),
                  ],
                ),
              ),
            ),
          ],
        ),
      );
    }

    return _TabletShell(
      page: 'uhf',
      onSelect: onSelect,
      rotator: vhfRotator,
      vhfMap: true,
      rightChildren: const [
        UhfRadioPanel(),
        SatRotatorPanel(),
        PolCtrlPanel(),
      ],
    );
  }
}

class _CamPage extends StatelessWidget {
  final ValueChanged<String> onSelect;

  const _CamPage({
    super.key,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context) {
    // The antenna camera (vhfcam-restream preview) is the page's primary
    // object: the feed takes the left pane's top slot at full width (see
    // _TabletShell.leftTop) with the DX map keeping the rest below it — its
    // az dial reads the VHF array the camera is watching. The right rail is
    // the IC-9700 audio-chain surface mirrored from the :8083 page. The cam
    // server is bus-independent and an accessory, so this page adds no faults-bar
    // slots; its own panels carry the offline states.
    final isPhone = MediaQuery.of(context).size.shortestSide < 600;

    if (isPhone) {
      return Container(
        color: AppTheme.page,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            _PageTopBar(page: 'cam', onSelect: onSelect),
            Expanded(
              child: SingleChildScrollView(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: const [
                    CamFeedPanel(),
                    CamRecordControls(),
                    CamRadioControls(),
                    SizedBox(height: 40),
                    FaultsBar(),
                  ],
                ),
              ),
            ),
          ],
        ),
      );
    }

    return _TabletShell(
      page: 'cam',
      onSelect: onSelect,
      rotator: vhfRotator,
      vhfMap: true,
      leftTop: const CamFeedPanel(),
      rightChildren: const [
        CamRecordControls(),
        CamRadioControls(),
      ],
    );
  }
}

/// The map of a phone page: a block of a fixed share of the screen height,
/// the first item of the scroll column.
class _PhoneMap extends StatelessWidget {
  final Widget child;

  const _PhoneMap({required this.child});

  @override
  Widget build(BuildContext context) {
    final h = (MediaQuery.of(context).size.height * 0.36).clamp(220.0, 340.0);
    return Container(
      height: h,
      decoration: BoxDecoration(
        color: AppTheme.pane,
        border: Border(bottom: BorderSide(color: AppTheme.cardLine)),
      ),
      child: child,
    );
  }
}

class _PageTopBar extends StatelessWidget {
  final String page;
  final ValueChanged<String> onSelect;

  /// A status part of the page, after the page tabs. With it the bar keeps
  /// one row: the tabs do not wrap, and the status part takes the rest of
  /// the width (the 75AUTO page).
  final Widget? trailing;

  /// The RX/TX annunciator at the right edge. The 75AUTO page has none: its
  /// TRANSMIT label and the red frame of Stop TX show the transmit.
  final bool rf;

  const _PageTopBar({
    required this.page,
    required this.onSelect,
    this.trailing,
    this.rf = true,
  });

  @override
  Widget build(BuildContext context) {
    // No link or offline-count indicators here: a dead MQTT link is the red
    // LINK DOWN banner, device trouble is the fault list. A healthy link is
    // not news.
    if (trailing != null) {
      // The same padding, spacing and top alignment as the bar of the other
      // pages, so the page tabs do not move when the page changes.
      return Container(
        color: AppTheme.card,
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                _PageNav(page: page, onSelect: onSelect),
                const SizedBox(width: 10),
                const _DxSettingsButton(),
              ],
            ),
            const SizedBox(width: 10),
            Expanded(child: trailing!),
            if (rf) ...[
              const SizedBox(width: 10),
              const _RfAnnunciator(),
            ],
          ],
        ),
      );
    }
    if (MediaQuery.of(context).size.shortestSide < 600) {
      // A phone: the tabs scale down to share one row with the settings
      // button and the annunciator, so the bar never takes a second row.
      return Container(
        color: AppTheme.card,
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
        child: Row(
          children: [
            Expanded(
              child: FittedBox(
                fit: BoxFit.scaleDown,
                alignment: Alignment.centerLeft,
                child: _PageNav(page: page, onSelect: onSelect),
              ),
            ),
            const SizedBox(width: 6),
            const _DxSettingsButton(),
            if (rf) ...[
              const SizedBox(width: 6),
              const _RfAnnunciator(),
            ],
          ],
        ),
      );
    }
    return Container(
      color: AppTheme.card,
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
      // The RX/TX annunciator is pinned to the right edge: at the left,
      // ahead of the page tabs, it read as one of the tabs.
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Expanded(
            // One row always: on a rail too narrow for them the tabs scale
            // down (_PageNav), the settings button never wraps below them.
            child: Row(
              children: [
                Flexible(child: _PageNav(page: page, onSelect: onSelect)),
                const SizedBox(width: 10),
                const _DxSettingsButton(),
              ],
            ),
          ),
          const SizedBox(width: 10),
          // Without the annunciator its room stays free, so the tabs get the
          // same width on every page and do not move.
          rf ? const _RfAnnunciator() : const SizedBox(width: _RfAnnunciator.minWidth),
        ],
      ),
    );
  }
}

/// The tablet top bar of the 75AUTO page: the status at the left, and the
/// top bar of the other pages in a block of the rail width at the right.
class _SplitTopBar extends StatelessWidget {
  final Widget status;
  final double railWidth;
  final Widget bar;

  const _SplitTopBar({required this.status, required this.railWidth, required this.bar});

  @override
  Widget build(BuildContext context) {
    // The bar block sets the height. The status fills the rest at the left.
    return Container(
      color: AppTheme.card,
      child: Stack(
        children: [
          Positioned(
            left: 0,
            top: 0,
            bottom: 0,
            right: railWidth,
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
              alignment: Alignment.centerLeft,
              child: status,
            ),
          ),
          Align(
            alignment: Alignment.topRight,
            child: Container(
              width: railWidth,
              decoration: BoxDecoration(border: Border(left: BorderSide(color: AppTheme.cardLine))),
              child: bar,
            ),
          ),
        ],
      ),
    );
  }
}

/// Page navigation. Deliberately NOT drawn as action buttons: condensed
/// display type, no outline, the active page carried by an accent underline
/// — a tap that changes the view must not look like a tap that keys a PA.
class _PageNav extends StatelessWidget {
  final String page;
  final ValueChanged<String> onSelect;

  const _PageNav({required this.page, required this.onSelect});

  static const _pages = [
    ('Station', 'station'),
    ('HF', 'hf'),
    ('UHF', 'uhf'),
    ('CAM', 'cam'),
    ('75AUTO', '75auto'),
  ];

  @override
  Widget build(BuildContext context) {
    return Container(
      decoration: BoxDecoration(
        border: Border(bottom: BorderSide(color: AppTheme.cardLine)),
      ),
      // Five tabs fill the narrow right column of the tablet shell. Should a
      // font ever run wider than the bundled one, the tabs scale down
      // instead of overflowing.
      child: FittedBox(
        fit: BoxFit.scaleDown,
        alignment: Alignment.centerLeft,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final (label, id) in _pages)
              _NavTab(label: label, active: page == id, onTap: () => onSelect(id)),
          ],
        ),
      ),
    );
  }
}

class _NavTab extends StatelessWidget {
  final String label;
  final bool active;
  final VoidCallback onTap;

  const _NavTab({required this.label, required this.active, required this.onTap});

  @override
  Widget build(BuildContext context) {
    // Phones: smaller type and less padding so the five tabs fit on the
    // annunciator's row.
    final isPhone = MediaQuery.of(context).size.shortestSide < 600;
    return Semantics(
      selected: active,
      button: true,
      child: InkWell(
        onTap: onTap,
        child: Container(
          constraints: const BoxConstraints(minHeight: 48, minWidth: 48),
          padding: EdgeInsets.symmetric(horizontal: isPhone ? 4 : 14),
          alignment: Alignment.center,
          decoration: BoxDecoration(
            color: active ? AppTheme.pane : null,
            border: Border(
              bottom: BorderSide(color: active ? AppTheme.accent : Colors.transparent, width: 3),
            ),
          ),
          child: Text(
            label,
            style: AppTheme.body(
              isPhone ? 16 : 20,
              // Inactive tabs in full text colour too: the accent underline
              // and the pane fill mark the open page, not dimmed text.
              color: AppTheme.txt,
              weight: active ? FontWeight.w700 : FontWeight.w500,
              letterSpacing: 0.04,
            ),
          ),
        ),
      ),
    );
  }
}

/// Annunciator, pinned to the right of the top bar: plain RX text (no tile) while no carrier is up,
/// lit solid orange TX / TUNE while any RF path reports one (see
/// [BusStore.rfState]). Always present, so the bar never reflows on key-up.
class _RfAnnunciator extends StatelessWidget {
  const _RfAnnunciator();

  static const double minWidth = 72;

  @override
  Widget build(BuildContext context) {
    final rf = context.select<BusStore, RfState>((s) => s.rfState);
    final lit = rf != RfState.rx;
    // Transmit is red on every page, as Stop TX is. Tune stays orange.
    final fill = rf == RfState.tx ? AppTheme.red : AppTheme.orange;
    final label = switch (rf) {
      RfState.tx => 'TX',
      RfState.tune => 'TUNE',
      RfState.rx => 'RX',
    };
    return Container(
      key: const ValueKey('rf-annunciator'),
      // No Container.alignment: inside the top bar that would
      // stretch the tile to the full row width. Center with factors 1
      // sizes it to its label (floored by the min constraints).
      constraints: const BoxConstraints(minWidth: minWidth, minHeight: 48),
      padding: const EdgeInsets.symmetric(horizontal: 12),
      // A status, not a key: unlit (RX) it has no fill and no border, so it
      // does not read as a button; lit (TX, TUNE) it is the solid orange tile.
      decoration: BoxDecoration(
        color: lit ? fill : null,
        border: Border.all(color: lit ? fill : Colors.transparent),
        borderRadius: BorderRadius.circular(4),
      ),
      child: Center(
        widthFactor: 1,
        heightFactor: 1,
        child: Text(
          label,
          style: AppTheme.display(20,
              color: !lit ? AppTheme.txtMute : (rf == RfState.tx ? Colors.white : AppTheme.activeButtonText),
              weight: FontWeight.w700,
              letterSpacing: 0.1),
        ),
      ),
    );
  }
}

class _DxSettingsButton extends StatelessWidget {
  const _DxSettingsButton();

  @override
  Widget build(BuildContext context) {
    return InkWell(
      borderRadius: BorderRadius.circular(4),
      onTap: () => showSettingsSheet(context),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
        decoration: BoxDecoration(
          color: AppTheme.pane,
          border: Border.all(color: AppTheme.cardLineHi),
          borderRadius: BorderRadius.circular(4),
        ),
        child: Tooltip(
          message: 'Settings',
          child: Icon(Icons.tune, size: 20, color: AppTheme.txt),
        ),
      ),
    );
  }
}

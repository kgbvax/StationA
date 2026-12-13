/// The 75AUTO page: the session of 75auto, the rule-driven FT8/FT4 operator
/// on bwpc, read from the logic slot `muehle/hf/auto-op`. The phone shows
/// it mirrored on the center screen of the car, so the page is built for a
/// glance: big readouts, high contrast, and in landscape no page scroll.
///
/// Landscape (about 914 x 411 dp on a phone, scaled up as a whole on a
/// larger screen): the top bar, the readout row,
/// the main area with the band selector, the band activity with Target and
/// Mode under it, the RX frequency list with Arm CQ and Stop TX under it,
/// and the DX card, and the bottom strip with the action log. Stop TX stays
/// in view under the RX list, also under the LINK DOWN banner.
///
/// Portrait on a tablet: the readouts and the control column on top, the
/// lists below in a scroll view.
///
/// Portrait on a phone (shortest side under 600 dp, the iPhone): the
/// essentials on one screen. The status strip, the presence card with
/// RENEW PRESENCE, the readouts, the DX card in short, and the newest line
/// of the action log on top. Arm CQ and Stop TX pinned at the bottom.
/// Between them a scroll area with the Start while no session is open, and
/// MORE, closed by default, with Target and Mode, the bands, the band
/// activity, the RX list and the whole action log.
///
/// The page owns one [AutoCommander] for its controls. A `/state.error`
/// of 75auto and the faults of its inputs (see [autoInputFaults]) show as
/// a red line: in landscape in place of the action log, in portrait under
/// the status strip. Healthy inputs show nothing. Refused commands show next to their
/// controls, not there.
library;

import 'dart:math' as math;

import 'package:clock/clock.dart';
import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../mqtt/mqtt_service.dart';
import '../../store/bus_store.dart';

import '../theme.dart';
import 'action_log_strip.dart';
import 'auto_commands.dart';
import 'auto_controls.dart';
import 'auto_live.dart';
import 'auto_readouts.dart';
import 'auto_start_panel.dart';
import 'auto_top_bar.dart';
import 'band_selector.dart';
import 'busy_map.dart';
import 'decode_list.dart';
import 'dx_card.dart';
import 'input_faults.dart';
import 'presence_card.dart';
import 'rx_list.dart';

/// Builds the console top bar with an optional status part on its right.
typedef AutoTopBarBuilder = Widget Function(Widget? trailing);

/// The heights of the landscape layout.
const autoReadoutHeight = autoReadoutRowHeight;

/// The landscape design size of the area under the top bar: a phone in
/// landscape. On a larger screen (the mirrored phone on the car screen, a
/// tablet) that area lays out at this size and scales up as a whole, so
/// text and controls grow with the width. The factor is at most
/// [autoMaxScale]. The top bar does not scale: it is the bar of every
/// page, and its page tabs stay in place.
const autoDesignWidth = 914.0;
const autoDesignHeight = 350.0;
const autoMaxScale = 2.0;

/// The scale factor of the landscape page for a [width] x [height] area.
/// Up to 5 % over the design size gives room, not scale.
double autoScaleFor(double width, double height) {
  final k = math.min(width / autoDesignWidth, height / autoDesignHeight);
  if (k < 1.05) return 1.0;
  return k.clamp(1.0, autoMaxScale);
}

const autoBottomHeight = 36.0;
const autoGap = 4.0;

class AutoPage extends StatefulWidget {
  final AutoTopBarBuilder topBar;

  const AutoPage({super.key, required this.topBar});

  @override
  State<AutoPage> createState() => _AutoPageState();
}

class _AutoPageState extends State<AutoPage> {
  late final AutoCommander _commander;

  /// Lives with the store, so a pending start outlasts a page change.
  late final AutoStarter _starter;

  AutoTopBarBuilder get topBar => widget.topBar;

  @override
  void initState() {
    super.initState();
    _commander = AutoCommander(store: context.read<BusStore>(), mqtt: context.read<MqttService>());
    _starter = AutoStarter.of(context.read<BusStore>(), context.read<MqttService>());
  }

  @override
  void dispose() {
    _commander.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return MultiProvider(
      providers: [
        ChangeNotifierProvider<AutoCommander>.value(value: _commander),
        ChangeNotifierProvider<AutoStarter>.value(value: _starter),
      ],
      child: LayoutBuilder(
        builder: (context, c) {
          final landscape = c.maxWidth > c.maxHeight;
          if (!landscape) {
            final phone = MediaQuery.of(context).size.shortestSide < 600;
            return Container(color: AppTheme.page, child: phone ? _phone() : _portrait());
          }
          return Container(
            color: AppTheme.page,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                topBar(const AutoStatusStrip()),
                Expanded(child: LayoutBuilder(builder: (context, b) => _scaled(context, b.biggest))),
              ],
            ),
          );
        },
      ),
    );
  }

  /// The area under the top bar, scaled up as a whole on a larger screen.
  /// Taps scale with it.
  Widget _scaled(BuildContext context, Size size) {
    final k = autoScaleFor(size.width, size.height);
    if (k <= 1.0) return _landscape();
    final inner = Size(size.width / k, size.height / k);
    return FittedBox(
      key: const ValueKey('auto-page-scaled'),
      fit: BoxFit.contain,
      alignment: Alignment.topCenter,
      child: MediaQuery(
        data: MediaQuery.of(context).copyWith(size: inner),
        child: SizedBox(width: inner.width, height: inner.height, child: _landscape()),
      ),
    );
  }

  Widget _landscape() {
    const gap = SizedBox(width: autoGap, height: autoGap);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Expanded(
          child: Padding(
            padding: const EdgeInsets.all(autoGap),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                const SizedBox(height: autoReadoutHeight, child: AutoReadouts()),
                gap,
                Expanded(
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      const SizedBox(width: 94, child: BandSelector()),
                      gap,
                      const Expanded(
                        child: AutoStartSlot(
                          orElse: Column(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: [
                              Expanded(child: DecodeList()),
                              SizedBox(height: autoGap),
                              AutoTargetMode(),
                            ],
                          ),
                        ),
                      ),
                      gap,
                      const Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.stretch,
                          children: [
                            Expanded(child: RxList()),
                            SizedBox(height: autoGap),
                            AutoControls(targetMode: false),
                          ],
                        ),
                      ),
                      gap,
                      const SizedBox(width: 256, child: DxCard()),
                    ],
                  ),
                ),
                gap,
                const SizedBox(
                  height: autoBottomHeight,
                  child: AutoErrorLine(orElse: ActionLogStrip()),
                ),
              ],
            ),
          ),
        ),
      ],
    );
  }

  Widget _portrait() {
    const gap = SizedBox(width: autoGap, height: autoGap);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        topBar(null),
        Padding(
          padding: const EdgeInsets.fromLTRB(autoGap, autoGap, autoGap, 0),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: const [
              AutoStatusStrip(oneRow: false),
              AutoErrorLine(),
              gap,
              AutoReadouts(twoRows: true),
              gap,
              BusyMapStrip(),
              gap,
              SizedBox(height: 208, child: DxCard()),
              gap,
              AutoControls(),
            ],
          ),
        ),
        Expanded(
          child: SingleChildScrollView(
            key: const ValueKey('auto-portrait-scroll'),
            padding: const EdgeInsets.all(autoGap),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: const [
                AutoStartSlot(orElse: SizedBox.shrink(), panelHeight: 420),
                BandSelector(horizontal: true),
                gap,
                SizedBox(height: 300, child: DecodeList()),
                gap,
                SizedBox(height: 200, child: RxList()),
                gap,
                ActionLogStrip(vertical: true),
              ],
            ),
          ),
        ),
      ],
    );
  }

  Widget _phone() {
    const gap = SizedBox(width: autoGap, height: autoGap);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        topBar(null),
        Padding(
          padding: const EdgeInsets.fromLTRB(autoGap, autoGap, autoGap, 0),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: const [
              // No presence chip and no age of fresh data: the presence card
              // in NOW shows the time left, and the age shows only as a
              // warning.
              AutoStatusStrip(oneRow: false, showMode: false, quietAge: true, showTransmit: false),
              AutoStatusBlock(),
              AutoErrorLine(),
              gap,
              AutoReadouts(twoRows: true, phone: true),
              gap,
              BusyMapStrip(),
            ],
          ),
        ),
        const Expanded(child: _PhoneLower()),
        // Clear of the rounded corners and the home bar of the phone: the
        // page sits under both, so the pinned row needs its own margin.
        Builder(builder: (context) {
          final inset = MediaQuery.of(context).viewPadding;
          return Padding(
            padding: EdgeInsets.fromLTRB(
              autoGap + 8,
              0,
              autoGap + 8,
              (inset.bottom > 0 ? inset.bottom - 8 : 0) + autoGap + 6,
            ),
            child: const Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [AutoPhoneSessionBar(), AutoControls(targetMode: false, solidStop: true)],
            ),
          );
        }),
      ],
    );
  }
}

/// The lower part of the phone page: the Start panel while it shows, else
/// the segments of the page.
class _PhoneLower extends StatelessWidget {
  const _PhoneLower();

  @override
  Widget build(BuildContext context) {
    final st = context.watch<AutoStarter>();
    return AutoTicker(
      period: const Duration(seconds: 1),
      builder: (context, _) {
        if (!st.showPanel(clock.now())) return const _PhoneSegments();
        return const SingleChildScrollView(
          key: ValueKey('auto-phone-scroll'),
          padding: EdgeInsets.all(autoGap),
          child: AutoStartSlot(orElse: SizedBox.shrink(), panelHeight: 420),
        );
      },
    );
  }
}

/// The segments of the phone page.
enum PhoneSegment {
  now('Now'),
  decodes('Decodes'),
  rx('RX'),
  control('Control');

  final String label;
  const PhoneSegment(this.label);
}

/// The segments of the phone page: now (the presence card, the DX station
/// with Approve and Reject, and the whole action log), the band activity,
/// the RX list, and Target, Mode, the band pills and END SESSION. The chosen list fills
/// the height that is left. The choice stays while the page shows. While a
/// proposal waits for Approve or Reject, NOW shows in amber.
class _PhoneSegments extends StatefulWidget {
  const _PhoneSegments();

  @override
  State<_PhoneSegments> createState() => _PhoneSegmentsState();
}

class _PhoneSegmentsState extends State<_PhoneSegments> {
  PhoneSegment _seg = PhoneSegment.now;

  @override
  Widget build(BuildContext context) {
    const gap = SizedBox(width: autoGap, height: autoGap);
    final pending = context.select<BusStore, bool>((s) => s.autoOp?.pending != null);
    final Widget body = switch (_seg) {
      // The log fills the height that the cards leave, so no empty space
      // stays above the pinned buttons. On a short screen it scrolls.
      PhoneSegment.now => const CustomScrollView(slivers: [
          SliverToBoxAdapter(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [PresenceCard(compact: true), gap, DxSummary(hideIdle: true), gap],
            ),
          ),
          SliverFillRemaining(hasScrollBody: false, child: ActionLogStrip(vertical: true)),
        ]),
      PhoneSegment.decodes => const DecodeList(showTitle: false),
      PhoneSegment.rx => const RxList(),
      PhoneSegment.control => const SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [AutoTargetMode(), gap, BandSelector(horizontal: true)],
          ),
        ),
    };
    return Padding(
      padding: const EdgeInsets.all(autoGap),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          // Tabs in the style of the page tabs at the top: a hairline under
          // the row, and the open tab with a pane fill and an accent line.
          Container(
            decoration: BoxDecoration(border: Border(bottom: BorderSide(color: AppTheme.cardLine))),
            child: Row(children: [
              for (final seg in PhoneSegment.values) Expanded(child: _segButton(seg, pending)),
            ]),
          ),
          gap,
          Expanded(child: KeyedSubtree(key: ValueKey('auto-phone-${_seg.name}'), child: body)),
        ],
      ),
    );
  }

  Widget _segButton(PhoneSegment seg, bool pending) {
    final on = seg == _seg;
    final alert = pending && seg == PhoneSegment.now && !on;
    return Semantics(
      selected: on,
      button: true,
      child: InkWell(
        key: ValueKey('auto-phone-seg-${seg.name}'),
        onTap: () => setState(() => _seg = seg),
        child: Container(
          constraints: const BoxConstraints(minHeight: 48),
          alignment: Alignment.center,
          decoration: BoxDecoration(
            color: on ? AppTheme.pane : null,
            border: Border(bottom: BorderSide(color: on ? AppTheme.accent : Colors.transparent, width: 3)),
          ),
          child: FittedBox(
            fit: BoxFit.scaleDown,
            child: Text(alert ? '${seg.label} !' : seg.label,
                style: AppTheme.body(16,
                    color: alert ? AppTheme.amber : AppTheme.txt,
                    weight: on ? FontWeight.w700 : FontWeight.w500,
                    letterSpacing: 0.04)),
          ),
        ),
      ),
    );
  }
}


/// The `/state.error` of 75auto and the input faults as one red line.
/// Without either it shows [orElse], or nothing. Plain text only.
class AutoErrorLine extends StatelessWidget {
  final Widget? orElse;

  const AutoErrorLine({super.key, this.orElse});

  @override
  Widget build(BuildContext context) {
    final text = context.select<BusStore, String>((s) => autoErrorText(s.autoOp?.error, autoInputFaultsNow(s)));
    if (text.isEmpty) return orElse ?? const SizedBox.shrink();
    return Container(
      key: const ValueKey('auto-error'),
      constraints: const BoxConstraints(minHeight: 28),
      padding: const EdgeInsets.symmetric(horizontal: 8),
      margin: orElse == null ? const EdgeInsets.only(top: autoGap) : EdgeInsets.zero,
      alignment: Alignment.centerLeft,
      decoration: BoxDecoration(
        color: AppTheme.blend(AppTheme.red, 0.12),
        border: Border.all(color: AppTheme.blend(AppTheme.red, 0.7)),
        borderRadius: BorderRadius.circular(4),
      ),
      child: Text(
        text,
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: AppTheme.mono(12, color: AppTheme.red, weight: FontWeight.w600),
      ),
    );
  }
}

/// The text of the error line: the 75auto error first, then the input
/// faults. Empty when there is nothing to show.
String autoErrorText(String? error, List<String> faults) => [
  if (error != null && error.isNotEmpty) '75AUTO ERROR · $error',
  if (faults.isNotEmpty) 'INPUT FAULT · ${faults.join(' · ')}',
].join(' · ');

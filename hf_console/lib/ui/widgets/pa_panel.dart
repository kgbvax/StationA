import 'dart:math' as math;

import 'package:clock/clock.dart';
import 'package:flutter/material.dart';
import 'package:flutter/scheduler.dart';
import 'package:provider/provider.dart';
import '../../store/bus_store.dart';
import '../../mqtt/mqtt_service.dart';
import '../../store/wiring.dart';
import '../theme.dart';
import 'card_container.dart';
import 'stepped_pulse.dart';
import 'status_pill.dart';

class PaPanel extends StatefulWidget {
  const PaPanel({super.key});

  @override
  State<PaPanel> createState() => _PaPanelState();
}

class _PaPanelState extends State<PaPanel> with SingleTickerProviderStateMixin {
  // Meter ballistics: instant attack, slow release on the bars, and a held
  // peak marker, so a speech/FT8 envelope reads steadily instead of
  // jumping with every /state update.
  final _fwd = _Ballistics(min: 0, max: 1200);
  final _swr = _Ballistics(min: 1.0, max: 4.0);

  // Decay runs on a frame Ticker, not a Timer: one step per displayed frame,
  // timed by the frame's own vsync timestamp. A free-running 33 ms Timer beat
  // against the 60/120 Hz display — steps landed 1, 2 or 3 frames apart and
  // the peak markers visibly stuttered on the way down. The ticker only runs
  // while something still settles, so the cost stays bounded to decays.
  late final Ticker _decayTicker = createTicker(_decayTick);
  Duration _lastElapsed = Duration.zero;

  /// Keep the decay ticker running exactly while a bar or marker still
  /// stands above the live reading; once everything has settled it stops
  /// until the next burst.
  void _syncDecayTicker() {
    if (_fwd.settling || _swr.settling) {
      if (!_decayTicker.isActive) {
        _lastElapsed = Duration.zero;
        _decayTicker.start();
      }
    } else if (_decayTicker.isActive) {
      _decayTicker.stop();
    }
  }

  void _decayTick(Duration elapsed) {
    if (!mounted) return;
    // dt from consecutive frame timestamps (evenly spaced at the display
    // rate), so every frame moves the marker by the same amount.
    final dt = (elapsed - _lastElapsed).inMicroseconds / 1e6;
    _lastElapsed = elapsed;
    final now = clock.now();
    setState(() {
      _fwd.tick(dt, now);
      _swr.tick(dt, now);
    });
    _syncDecayTicker();
  }

  @override
  void dispose() {
    _decayTicker.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final store = context.watch<BusStore>();
    final mqtt = context.read<MqttService>();

    final slot = store.slots['muehle/hf/pa'];
    final online = (slot?.isOnline ?? false) && store.linkUp;
    final mode = store.stateValueAs<String>('muehle/hf/pa', 'mode') ?? 'standby';
    final keyed = store.stateValueAs<String>('muehle/hf/pa', 'keyed') ?? 'rx';
    final fault = store.stateValueAs<String>('muehle/hf/pa', 'fault') ?? 'none';
    final error = store.stateValueAs<String>('muehle/hf/pa', 'error') ?? '';
    final fwd = store.stateValueAs<num>('muehle/hf/pa', 'fwd_power_w')?.toDouble() ?? 0.0;
    final swr = store.stateValueAs<num>('muehle/hf/pa', 'swr')?.toDouble() ?? 1.0;

    // Cross-links: the PA remote-on relay (hf/switch) and the amp's own
    // power telemetry both gate operation but live on other slots — without
    // them a dead amp presents as a healthy standby PA. Unknown state must
    // not be asserted as 'off': a silent/cleared hf/switch slot knows nothing
    // about the relay, and claiming it open would fabricate a no-RF verdict.
    final paRelayState = store.stateValueAs<String>('muehle/hf/switch', 'pa');
    final paPower = store.stateValueAs<String>('muehle/hf/pa', 'power');

    final now = clock.now();
    _fwd.sample(fwd, now);
    _swr.sample(swr, now);
    _syncDecayTicker();

    final (suffix, suffixColor) =
        _paState(keyed, fault, error, paRelayState, paPower) ?? ('', null);

    void setMode(String value) {
      if (!online) return;
      mqtt.publish(
        cmdTopic('hf/pa'),
        paSetModePayload(value),
        retain: cmdRetain['muehle/hf/pa']!,
      );
    }

    return CardContainer(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          CardHeader(
            title: 'PA',
            trailing: StatusPill(
              slots: const ['muehle/hf/pa'],
              label: 'ACOM 1200S',
              suffix: suffix.isEmpty ? null : suffix,
              suffixColor: suffixColor,
              stickySuffix: true, // FAULT diagnoses survive a dead link
            ),
          ),
          // The mode switch spans both meter rows: it sizes to the meters
          // (Positioned top/bottom), so it never sets the card's height.
          Stack(
            children: [
              Padding(
                padding: const EdgeInsets.only(right: _PaModeSwitch.width + 10),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    _Meter(
                      value: _fwd.bar,
                      max: 1200,
                      unit: 'W FWD',
                      ticks: const [(0, '0'), (500, '500'), (1000, '1000'), (1200, '1200')],
                      fillColor: AppTheme.green,
                      compact: true,
                      // Always non-null: a marker that vanished at zero would
                      // remove its reserved row and jump the layout. At zero
                      // the triangle parks at the origin instead.
                      marker: _fwd.peakFraction,
                      markerKey: const ValueKey('pa-fwd-peak'),
                    ),
                    const SizedBox(height: 10),
                    _Meter(
                      value: _swr.bar,
                      // SWR cannot go below 1.0 — the scale starts there, so
                      // a perfect match reads as an empty bar.
                      min: 1.0,
                      max: 4.0,
                      unit: 'SWR',
                      ticks: const [(1.0, '1.0'), (1.5, '1.5'), (3.0, '3.0'), (4.0, '4.0')],
                      fillColor: AppTheme.amber,
                      compact: true,
                      marker: _swr.peakFraction,
                      markerKey: const ValueKey('pa-swr-peak'),
                    ),
                  ],
                ),
              ),
              Positioned(
                top: 0,
                bottom: 0,
                right: 0,
                width: _PaModeSwitch.width,
                child: _PaModeSwitch(
                  key: const ValueKey('pa-mode-switch'),
                  operate: mode == 'operate',
                  onChanged: online ? (operate) => setMode(operate ? 'operate' : 'standby') : null,
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }

  /// Irregular states only — the pill shows the plain green device name
  /// while the amp is online and unremarkable (operate or standby), so
  /// regular states return null. Offline is the pill's own concern.
  (String, Color)? _paState(String keyed, String fault, String error, String? paRelayState, String? paPower) {
    if (fault.isNotEmpty && fault != 'none') {
      final label = error.isNotEmpty ? error.toUpperCase() : fault.toUpperCase();
      return (label, AppTheme.red);
    }
    // A live transmit outranks relay/power plumbing: an amber 'relay off'
    // suffix must never sit where red 'TX' belongs — the relay bookkeeping is
    // the subordinate fact of the two.
    if (keyed == 'tx') return ('TX', AppTheme.red);
    if (paRelayState == null) return ('RELAY ?', AppTheme.amber);
    if (paRelayState == 'off') return ('PA RELAY OFF', AppTheme.amber);
    if (paPower == 'off') return ('PA OFF', AppTheme.amber);
    if (keyed == 'inhibited') return ('INHIBITED', AppTheme.amber);
    return null;
  }
}

/// The PA mode as one two-position lever switch: OPERATE up, STANDBY down.
///
/// One control, because the amp has one mode: two buttons showed the same
/// fact twice and asked which one was lit. The thumb carries the live mode's
/// colour: cyan for OPERATE, the slow amber pulse for STANDBY (the deliberate
/// not-TX-ready state, as on the amber keys elsewhere). The track shows the other
/// position's word faintly, so the target of a flip is always visible.
///
/// A tap anywhere flips it; a vertical drag sets the position it points to.
/// The thumb follows the bus, not the gesture: it moves when the bridge
/// reports the new mode. Disabled (offline, link down) it holds the last mode
/// in solid colour without the pulse, as the old disabled key did.
class _PaModeSwitch extends StatefulWidget {
  static const double width = 96;

  final bool operate;

  /// Null disables the switch.
  final ValueChanged<bool>? onChanged;

  const _PaModeSwitch({super.key, required this.operate, required this.onChanged});

  @override
  State<_PaModeSwitch> createState() => _PaModeSwitchState();
}

class _PaModeSwitchState extends State<_PaModeSwitch> {
  final SteppedPulse _pulse = SteppedPulse(halfPeriod: const Duration(milliseconds: 1440));
  static const double _inset = 3;
  double _dragDy = 0;

  @override
  void dispose() {
    _pulse.dispose();
    super.dispose();
  }

  void _set(bool operate) {
    if (operate != widget.operate) widget.onChanged?.call(operate);
  }

  @override
  Widget build(BuildContext context) {
    final enabled = widget.onChanged != null;
    final reduceMotion = MediaQuery.disableAnimationsOf(context);
    final pulsing = !widget.operate && enabled && !reduceMotion;
    if (pulsing) {
      _pulse.start();
    } else {
      _pulse.stop();
    }

    final labelStyle = AppTheme.mono(14, weight: FontWeight.w600);
    Widget word(String text, Color color) =>
        Center(child: Text(text, maxLines: 1, style: labelStyle.copyWith(color: color)));
    final idleWord = enabled ? AppTheme.txtMute : AppTheme.txtFaint;
    final amberDim = Color.lerp(AppTheme.amber, AppTheme.pane, 0.55)!;

    return Semantics(
      container: true,
      button: true,
      enabled: enabled,
      toggled: widget.operate,
      label: 'PA operate',
      value: widget.operate ? 'operate' : 'standby',
      excludeSemantics: true,
      child: Tooltip(
        message: enabled ? '' : 'PA offline — mode unchangeable',
        child: GestureDetector(
          behavior: HitTestBehavior.opaque,
          onTap: enabled ? () => _set(!widget.operate) : null,
          // Direction from the distance travelled, or from the fling speed
          // for a short flick; a drag that barely moved does nothing.
          onVerticalDragStart: enabled ? (_) => _dragDy = 0 : null,
          onVerticalDragUpdate: enabled ? (d) => _dragDy += d.delta.dy : null,
          onVerticalDragEnd: enabled
              ? (d) {
                  final v = d.primaryVelocity ?? 0;
                  if (_dragDy.abs() >= 12) {
                    _set(_dragDy < 0);
                  } else if (v.abs() > 200) {
                    _set(v < 0);
                  }
                }
              : null,
          child: Container(
            // The track is recessed (page colour, darker than the pane the
            // keys sit on), so it reads as a slot the thumb travels in.
            decoration: BoxDecoration(
              color: AppTheme.page,
              border: Border.all(color: enabled ? AppTheme.cardLineHi : AppTheme.cardLine, width: 1.4),
              borderRadius: BorderRadius.circular(4),
            ),
            padding: const EdgeInsets.all(_inset),
            child: LayoutBuilder(
              builder: (context, c) {
                final half = c.maxHeight / 2;
                return Stack(
                  children: [
                    // The idle words sit in the track; the thumb covers its own.
                    Positioned(top: 0, left: 0, right: 0, height: half, child: word('OPERATE', idleWord)),
                    Positioned(bottom: 0, left: 0, right: 0, height: half, child: word('STANDBY', idleWord)),
                    AnimatedPositioned(
                      duration: reduceMotion ? Duration.zero : const Duration(milliseconds: 140),
                      curve: Curves.easeOut,
                      top: widget.operate ? 0 : half,
                      left: 0,
                      right: 0,
                      height: half,
                      child: RepaintBoundary(
                        child: AnimatedBuilder(
                          animation: _pulse,
                          builder: (context, _) {
                            final Color fill = widget.operate
                                ? (enabled ? AppTheme.accent : Color.lerp(AppTheme.accent, AppTheme.pane, 0.45)!)
                                : pulsing
                                    ? Color.lerp(amberDim, AppTheme.amber, _pulse.value)!
                                    : AppTheme.amber;
                            return Container(
                              key: const ValueKey('pa-mode-thumb'),
                              decoration: BoxDecoration(color: fill, borderRadius: BorderRadius.circular(2)),
                              child: word(widget.operate ? 'OPERATE' : 'STANDBY', AppTheme.activeButtonText),
                            );
                          },
                        ),
                      ),
                    ),
                  ],
                );
              },
            ),
          ),
        ),
      ),
    );
  }
}

/// Peak-reading meter ballistics for one scale.
///
/// The bar rises instantly and releases exponentially toward the live
/// reading. The peak marker rises instantly, holds for [holdTime], then
/// drains linearly (full scale in [peakDrainTime]) — never below the bar.
class _Ballistics {
  final double min;
  final double max;

  static const double releaseTau = 0.6; // s
  static const Duration holdTime = Duration(seconds: 2);
  static const double peakDrainTime = 10; // s for a full-scale peak

  double _live;
  double bar;
  double peak;
  DateTime? _peakAt;

  _Ballistics({required this.min, required this.max})
      : _live = min,
        bar = min,
        peak = min;

  double get _span => max - min;

  /// Peak position as a fraction of the scale (0..1).
  double get peakFraction => ((peak - min) / _span).clamp(0.0, 1.0);

  /// True while the bar or marker still stands above where it will settle.
  bool get settling => bar > _live || peak > bar;

  void sample(double live, DateTime now) {
    _live = live;
    if (live > bar) bar = live;
    if (live >= peak) {
      peak = live;
      _peakAt = now;
    }
  }

  void tick(double dt, DateTime now) {
    if (bar > _live) {
      bar = _live + (bar - _live) * math.exp(-dt / releaseTau);
      if (bar - _live < 0.005 * _span) bar = _live;
    }
    final held = _peakAt != null && now.difference(_peakAt!) < holdTime;
    if (!held) peak -= _span / peakDrainTime * dt;
    if (peak < bar) peak = bar;
  }
}

class _Meter extends StatelessWidget {
  final double value;
  final double min;
  final double max;
  final String unit;

  /// Scale labels as (value, text). Each label sits at its value's true
  /// position on the bar, so the ticks line up with the fill and markers.
  final List<(double, String)> ticks;
  final Color fillColor;
  final bool compact;

  /// Optional peak marker, as a fraction of the scale (0..1): a downward
  /// triangle above the bar. Its row is reserved only while [marker] is
  /// non-null, so a meter whose marker toggles to null at zero would jump
  /// its layout — pass 0 there and the marker parks at the origin.
  final double? marker;
  final Key? markerKey;

  const _Meter({
    required this.value,
    this.min = 0,
    required this.max,
    required this.unit,
    required this.ticks,
    required this.fillColor,
    this.compact = false,
    this.marker,
    this.markerKey,
  });

  static const double _markerSize = 7;
  static const double _markerGap = 1;

  @override
  Widget build(BuildContext context) {
    final fraction = _fractionOf(value);
    final valueStyle = AppTheme.mono(compact ? 18 : 24, weight: FontWeight.w700);
    final unitStyle = AppTheme.mono(compact ? 11 : 13, color: AppTheme.txtFaint);
    final labelStyle = AppTheme.mono(compact ? 9 : 11, color: AppTheme.txtFaint);
    final barHeight = compact ? 8.0 : 12.0;

    final markerSpace = marker != null ? _markerSize + _markerGap : 0.0;
    final stackHeight = barHeight + markerSpace;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text.rich(
          TextSpan(
            children: [
              TextSpan(text: value.toStringAsFixed(value < 10 ? 1 : 0), style: valueStyle),
              TextSpan(text: ' $unit', style: unitStyle),
            ],
          ),
        ),
        SizedBox(height: compact ? 2 : 3),
        SizedBox(
          key: const ValueKey('pa-meter-stack'),
          height: stackHeight,
          child: LayoutBuilder(
            builder: (context, constraints) {
              final w = constraints.maxWidth;
              return Stack(
                clipBehavior: Clip.none,
                children: [
                  Positioned(
                    top: markerSpace,
                    left: 0,
                    right: 0,
                    height: barHeight,
                    child: Container(decoration: BoxDecoration(color: AppTheme.pane, borderRadius: BorderRadius.circular(4), border: Border.all(color: AppTheme.cardLine))),
                  ),
                  Positioned(
                    top: markerSpace,
                    left: 0,
                    width: fraction * w,
                    height: barHeight,
                    child: Container(
                      decoration: BoxDecoration(
                        gradient: LinearGradient(colors: [fillColor, fillColor, AppTheme.orange]),
                        borderRadius: BorderRadius.circular(4),
                      ),
                    ),
                  ),
                  if (marker != null)
                    Positioned(
                      top: 0,
                      left: _markerLeft(marker!, w),
                      child: _TriangleMarker(key: markerKey, color: AppTheme.txt, pointDown: true, size: _markerSize),
                    ),
                ],
              );
            },
          ),
        ),
        SizedBox(height: compact ? 2 : 3),
        // Alignment(-1 + 2f) anchors the label's own f-point at f of the
        // width: the first label stays flush left, the last flush right,
        // and a middle label lands within a few px of its true position.
        Stack(
          children: [
            for (final (v, text) in ticks)
              Align(
                alignment: Alignment(-1 + 2 * _fractionOf(v), 0),
                heightFactor: 1,
                child: Text(text, style: labelStyle),
              ),
          ],
        ),
      ],
    );
  }

  double _fractionOf(double v) => ((v - min) / (max - min)).clamp(0.0, 1.0);

  double _markerLeft(double fraction, double width) {
    if (width <= _markerSize) return 0;
    return (fraction * width - _markerSize / 2).clamp(0.0, width - _markerSize);
  }
}

class _TriangleMarker extends StatelessWidget {
  final Color color;
  final bool pointDown;
  final double size;

  const _TriangleMarker({super.key, required this.color, required this.pointDown, this.size = 7});

  @override
  Widget build(BuildContext context) {
    return CustomPaint(
      size: Size(size, size),
      painter: _TrianglePainter(color: color, pointDown: pointDown),
    );
  }
}

class _TrianglePainter extends CustomPainter {
  final Color color;
  final bool pointDown;

  _TrianglePainter({required this.color, required this.pointDown});

  @override
  void paint(Canvas canvas, Size size) {
    final paint = Paint()
      ..color = color
      ..style = PaintingStyle.fill;
    final path = Path();
    if (pointDown) {
      // Apex at the bottom centre, pointing down toward the bar.
      path
        ..moveTo(0, 0)
        ..lineTo(size.width, 0)
        ..lineTo(size.width / 2, size.height);
    } else {
      // Apex at the top centre, pointing up toward the bar.
      path
        ..moveTo(0, size.height)
        ..lineTo(size.width, size.height)
        ..lineTo(size.width / 2, 0);
    }
    path.close();
    canvas.drawPath(path, paint);
  }

  @override
  bool shouldRepaint(covariant _TrianglePainter oldDelegate) =>
      oldDelegate.color != color || oldDelegate.pointDown != pointDown;
}

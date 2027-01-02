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
import 'panel_status.dart';
import 'two_way_switch.dart';

class PaPanel extends StatefulWidget {
  const PaPanel({super.key});

  @override
  State<PaPanel> createState() => _PaPanelState();
}

class _PaPanelState extends State<PaPanel> with SingleTickerProviderStateMixin {
  static const double _modeSwitchWidth = 104;
  static const double _powerWidth = 52;
  // Two segments of the standard button height plus the 1.4 px divider.
  static const double _modeSwitchHeight = 2 * TwoWaySwitch.height + 1.4;

  // Meter ballistics: instant attack, slow release on the bars, and a held
  // peak marker, so a speech/FT8 envelope reads steadily instead of
  // jumping with every /state update.
  final _fwd = _Ballistics(min: 0, max: 2000);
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
    final mode = store.stateValueAs<String>('muehle/hf/pa', 'mode');
    final fault = store.stateValueAs<String>('muehle/hf/pa', 'fault') ?? 'none';
    final error = store.stateValueAs<String>('muehle/hf/pa', 'error') ?? '';
    final fwd = store.stateValueAs<num>('muehle/hf/pa', 'fwd_power_w')?.toDouble() ?? 0.0;
    // The bridge sends 0 while there is no measurement; the scale starts at 1.
    final swr = math.max(1.0, store.stateValueAs<num>('muehle/hf/pa', 'swr')?.toDouble() ?? 1.0);

    // The amp's own state decides what the card says. The PLC remote-on relay
    // (hf/switch) does not: the PA can be on while that relay is off.
    final paPower = store.stateValueAs<String>('muehle/hf/pa', 'power');
    final paState = store.stateValueAs<String>('muehle/hf/pa', 'pa_state');
    final warming = paState == 'WARMUP';
    final cooling = paState == 'COOLDOWN';
    final secondsLeft = store.stateValueAs<num>('muehle/hf/pa', warming ? 'warmup_s' : 'cooldown_s')?.toInt();
    // Operate and standby exist only on a warm PA: in the other states no
    // segment is lit, so a warming PA does not read as standby.
    final modeLive = online && paPower != 'off' && !warming && !cooling;
    final keyed = store.stateValueAs<String>('muehle/hf/pa', 'keyed') == 'tx';
    final powerWritable = _powerWritable(slot?.meta);

    final now = clock.now();
    _fwd.sample(fwd, now);
    _swr.sample(swr, now);
    _syncDecayTicker();

    final name = deviceName(store, 'muehle/hf/pa', 'OM2000A+');
    final status = _statusLine(online, name, fault, error, paState, paPower, secondsLeft);

    void setMode(String value) {
      if (!modeLive) return;
      mqtt.publish(cmdTopic('hf/pa'), paSetModePayload(value), retain: cmdRetain['muehle/hf/pa']!);
    }

    final running = paPower == 'on' && !cooling;
    Future<void> togglePower() async {
      if (running && !await _confirmOff(context, warming: warming)) return;
      mqtt.publish(
        cmdTopic('hf/pa'),
        paSetPowerPayload(running ? 'off' : 'on'),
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
            trailing: status != null ? PanelStatusLine(status.$1, color: status.$2) : DeviceNameLabel(name),
          ),
          const SizedBox(height: 2),
          // The mode switch stands beside the meters, Operate above Standby,
          // centred on both meter rows (Positioned top/bottom): it never sets
          // the card's height, and the bars keep most of the width.
          Stack(
            children: [
              Padding(
                padding: EdgeInsets.only(right: _modeSwitchWidth + 12 + (powerWritable ? _powerWidth + 8 : 0)),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    _Meter(
                      label: 'Forward',
                      value: _fwd.bar,
                      max: 2000,
                      unit: 'W',
                      enabled: online,
                      ticks: const [(0, '0'), (500, '500'), (1000, '1000'), (1500, '1500'), (2000, '2000')],
                      fillColor: AppTheme.accent,
                      hotEnd: true,
                      // Always non-null: a marker that vanished at zero would
                      // remove its reserved row and jump the layout. At zero
                      // the triangle parks at the origin instead.
                      marker: _fwd.peakFraction,
                      markerKey: const ValueKey('pa-fwd-peak'),
                    ),
                    const SizedBox(height: 6),
                    _Meter(
                      label: 'SWR',
                      value: _swr.bar,
                      // SWR cannot go below 1.0 — the scale starts there, so
                      // a perfect match reads as an empty bar.
                      min: 1.0,
                      max: 4.0,
                      unit: '',
                      enabled: online,
                      ticks: const [(1.0, '1.0'), (1.5, '1.5'), (2.0, '2.0'), (3.0, '3.0'), (4.0, '4.0')],
                      // Normal is calm: the bar turns amber only from 2.0 and red
                      // from 3.0, the thresholds of the tuner panel and schematic.
                      fillColor: _swr.bar >= 3.0
                          ? AppTheme.red
                          : _swr.bar >= 2.0
                          ? AppTheme.amber
                          : AppTheme.accent,
                      marker: _swr.peakFraction,
                      markerKey: const ValueKey('pa-swr-peak'),
                    ),
                  ],
                ),
              ),
              if (powerWritable)
                Positioned(
                  top: 0,
                  bottom: 0,
                  right: _modeSwitchWidth + 8,
                  width: _powerWidth,
                  child: Center(
                    child: _PowerButton(
                      height: _modeSwitchHeight,
                      running: running,
                      busy: warming || cooling,
                      // Never off during a transmission; the bridge refuses it too.
                      onPressed: online && paPower != null && !keyed ? togglePower : null,
                    ),
                  ),
                ),
              Positioned(
                top: 0,
                bottom: 0,
                right: 0,
                width: _modeSwitchWidth,
                // Each segment is as tall as every other button (44 px),
                // centred on the meter rows, not stretched to their height.
                child: Center(
                  child: SizedBox(
                    height: _modeSwitchHeight,
                    child: TwoWaySwitch(
                      key: const ValueKey('pa-mode-switch'),
                      first: 'Operate',
                      second: 'Standby',
                      semanticsLabel: 'PA mode',
                      vertical: true,
                      firstColor: AppTheme.green,
                      secondColor: AppTheme.orange,
                      value: mode == null ? null : mode == 'operate',
                      onChanged: modeLive ? (operate) => setMode(operate ? 'operate' : 'standby') : null,
                    ),
                  ),
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }

  /// The one status sentence, for what the meters and the switch cannot
  /// show. Operate and standby are normal and get no line; neither does a
  /// key-up (the RX/TX annunciator in the top bar shows transmit).
  (String, Color)? _statusLine(
    bool online,
    String name,
    String fault,
    String error,
    String? paState,
    String? paPower,
    int? secondsLeft,
  ) {
    final hasFault = fault.isNotEmpty && fault != 'none';
    final faultText = hasFault ? 'Fault: ${sentenceCase(error.isNotEmpty ? error : fault)}.' : null;
    if (!online) {
      // A device-reported fault may be why the amp is unreachable: keep it.
      return ('$name is offline.${faultText != null ? ' Last $faultText' : ''}', AppTheme.red);
    }
    if (faultText != null) return (faultText, AppTheme.red);
    final left = secondsLeft != null && secondsLeft > 0
        ? ', ${secondsLeft ~/ 60}:${(secondsLeft % 60).toString().padLeft(2, '0')} left'
        : '';
    if (paState == 'WARMUP') return ('PA is warming up$left.', AppTheme.amber);
    if (paState == 'COOLDOWN') return ('PA is cooling down$left.', AppTheme.amber);
    if (paPower == 'off') return ('PA is switched off.', AppTheme.amber);
    return null;
  }
}

/// True when the bridge advertises `set_power` on the `power` field of /meta.
bool _powerWritable(Map<String, dynamic>? meta) {
  final expose = meta?['expose'];
  final fields = expose is Map ? expose['fields'] : null;
  return fields is List && fields.any((f) => f is Map && f['key'] == 'power' && f['writable'] == true);
}

Future<bool> _confirmOff(BuildContext context, {required bool warming}) async {
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text('PA off?', style: AppTheme.mono(14, weight: FontWeight.w700)),
      content: Text(
        warming
            ? 'This cancels the warm-up. The next start warms up again.'
            : 'The PA cools down and then switches off. The next start needs a warm-up of 3 minutes.',
      ),
      actions: [
        TextButton(onPressed: () => Navigator.of(ctx).pop(false), child: const Text('Cancel')),
        ElevatedButton(
          key: const ValueKey('pa-off-confirm'),
          style: AppTheme.actionButton(danger: true),
          onPressed: () => Navigator.of(ctx).pop(true),
          child: const Text('Switch off'),
        ),
      ],
    ),
  );
  return ok == true;
}

/// Soft power key of the PA. It shows the state from the bus: green on, amber
/// while the PA warms up or cools down, plain off.
class _PowerButton extends StatelessWidget {
  final double height;
  final bool running;
  final bool busy;
  final VoidCallback? onPressed;

  const _PowerButton({required this.height, required this.running, required this.busy, required this.onPressed});

  @override
  Widget build(BuildContext context) {
    final enabled = onPressed != null;
    final color = !enabled
        ? AppTheme.txtFaint
        : busy
        ? AppTheme.amber
        : running
        ? AppTheme.green
        : AppTheme.txt;
    return Semantics(
      button: true,
      enabled: enabled,
      label: running ? 'Switch PA off' : 'Switch PA on',
      excludeSemantics: true,
      child: GestureDetector(
        key: const ValueKey('pa-power'),
        behavior: HitTestBehavior.opaque,
        onTap: onPressed,
        child: Container(
          height: height,
          width: double.infinity,
          decoration: BoxDecoration(
            color: AppTheme.pane,
            borderRadius: BorderRadius.circular(4),
            border: Border.all(color: enabled && (running || busy) ? color : AppTheme.cardLineHi, width: 1.4),
          ),
          child: Column(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              Icon(Icons.power_settings_new, size: 24, color: color),
              const SizedBox(height: 4),
              Text(running ? 'On' : 'Off', style: AppTheme.mono(13, color: color, weight: FontWeight.w600)),
            ],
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

  _Ballistics({required this.min, required this.max}) : _live = min, bar = min, peak = min;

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
  final String label;
  final double value;
  final double min;
  final double max;
  final String unit;

  /// False while the PA is offline: no value, no fill, no marker, greyed
  /// text. A stale reading from a dead amp is not shown as live.
  final bool enabled;

  /// Scale labels as (value, text). Each label sits at its value's true
  /// position on the bar, so the ticks line up with the fill and markers.
  final List<(double, String)> ticks;
  final Color fillColor;

  /// Blend the fill into orange toward full scale (the power meter's hot end).
  final bool hotEnd;

  /// Peak marker, as a fraction of the scale (0..1): a downward triangle
  /// above the bar. Its row is always reserved; at zero the marker parks
  /// at the origin.
  final double marker;
  final Key? markerKey;

  const _Meter({
    required this.label,
    required this.value,
    this.min = 0,
    required this.max,
    required this.unit,
    required this.enabled,
    required this.ticks,
    required this.fillColor,
    this.hotEnd = false,
    required this.marker,
    this.markerKey,
  });

  static const double _markerSize = 7;
  static const double _markerGap = 1;
  static const double _barHeight = 8;

  @override
  Widget build(BuildContext context) {
    final fraction = enabled ? _fractionOf(value) : 0.0;
    // txtMute holds at least 4.5:1 on the card in every scheme; txtFaint
    // does not, so it is used only for the greyed-out offline panel.
    final textColor = enabled ? AppTheme.txt : AppTheme.txtFaint;
    final subColor = enabled ? AppTheme.txtMute : AppTheme.txtFaint;
    final valueStyle = AppTheme.mono(18, weight: FontWeight.w700, color: textColor);
    final unitStyle = AppTheme.mono(13, color: subColor);
    final labelStyle = AppTheme.mono(13, color: subColor, weight: FontWeight.w500);
    final tickStyle = AppTheme.mono(11, color: subColor);

    const markerSpace = _markerSize + _markerGap;
    const stackHeight = _barHeight + markerSpace;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          crossAxisAlignment: CrossAxisAlignment.baseline,
          textBaseline: TextBaseline.alphabetic,
          children: [
            Text(label, style: labelStyle),
            const Spacer(),
            Text.rich(
              key: ValueKey('pa-meter-value-$label'),
              TextSpan(
                children: [
                  TextSpan(text: enabled ? value.toStringAsFixed(value < 10 ? 1 : 0) : '–', style: valueStyle),
                  if (enabled && unit.isNotEmpty) TextSpan(text: ' $unit', style: unitStyle),
                ],
              ),
            ),
          ],
        ),
        const SizedBox(height: 2),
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
                    height: _barHeight,
                    child: Container(
                      decoration: BoxDecoration(
                        color: AppTheme.pane,
                        borderRadius: BorderRadius.circular(4),
                        border: Border.all(color: enabled ? AppTheme.cardLineHi : AppTheme.cardLine),
                      ),
                    ),
                  ),
                  Positioned(
                    top: markerSpace,
                    left: 0,
                    width: fraction * w,
                    height: _barHeight,
                    child: ClipRRect(
                      borderRadius: BorderRadius.circular(4),
                      // The colors belong to the scale, not to the filled
                      // part: the gradient spans the full bar width and the
                      // fill only reveals it, so 1000 W is always orange.
                      child: OverflowBox(
                        alignment: Alignment.centerLeft,
                        minWidth: w,
                        maxWidth: w,
                        child: Container(
                          key: const ValueKey('pa-meter-fill'),
                          decoration: BoxDecoration(
                            gradient: LinearGradient(
                              colors: hotEnd
                                  ? [fillColor, fillColor, AppTheme.orange, AppTheme.red]
                                  : [fillColor, fillColor],
                              // 0..2000 W: neutral to 500 W, orange at 1000 W, red from 1500 W.
                              stops: hotEnd ? const [0.0, 500 / 2000, 1000 / 2000, 1500 / 2000] : const [0.0, 1.0],
                            ),
                          ),
                        ),
                      ),
                    ),
                  ),
                  Positioned(
                    top: 0,
                    left: _markerLeft(enabled ? marker : 0, w),
                    child: _TriangleMarker(
                      key: markerKey,
                      color: enabled ? AppTheme.txt : Colors.transparent,
                      pointDown: true,
                      size: _markerSize,
                    ),
                  ),
                ],
              );
            },
          ),
        ),
        const SizedBox(height: 2),
        // Alignment(-1 + 2f) anchors the label's own f-point at f of the
        // width: the first label stays flush left, the last flush right,
        // and a middle label lands within a few px of its true position.
        Stack(
          children: [
            for (final (v, text) in ticks)
              Align(
                alignment: Alignment(-1 + 2 * _fractionOf(v), 0),
                heightFactor: 1,
                child: Text(text, style: tickStyle),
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

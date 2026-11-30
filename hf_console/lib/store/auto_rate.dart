/// The QSO rate of the 75AUTO page: logged QSOs per hour, as a moving
/// average over the last [autoRateWindow] on the band of that time.
///
/// The `/state` of 75auto has only the newest 12 lines of its action log,
/// so the console keeps its own history: each view adds its logged QSOs
/// (action `log-qso`, keyed by time, call and band) and the band of the
/// station at `now_ms`. The history starts when the console sees the first
/// view, and again after a gap in the views, so after a start, a reload or
/// a lost link it covers less than the window.
///
/// All times are on the clock of bwpc (`now_ms`, `time_ms`), never on the
/// local clock.
library;

import 'auto_op.dart';

/// The time of the moving average.
const autoRateWindow = Duration(minutes: 30);

/// The time that the rate graph shows.
const autoRateSpan = Duration(minutes: 60);

/// The time on a band before the rate of the band shows. A shorter time
/// gives a value from too few QSOs (one QSO in 2 minutes is 30/h).
const autoRateMinTime = Duration(minutes: 5);

/// The longest gap between two views that keeps the history.
const _maxGap = Duration(minutes: 2);

/// How long the history keeps a QSO or a band change.
const _keep = Duration(minutes: 120);

/// One logged QSO.
class AutoRateQso {
  final int timeMs;
  final String call;
  final String band;

  const AutoRateQso(this.timeMs, this.call, this.band);
}

/// The band of the station from [startMs].
class AutoRateBandSpan {
  final int startMs;
  final String band;

  const AutoRateBandSpan(this.startMs, this.band);
}

/// One point of the rate graph.
class AutoRatePoint {
  final int timeMs;
  final String band;

  /// QSOs per hour.
  final double rate;

  const AutoRatePoint(this.timeMs, this.band, this.rate);
}

/// The rate of one band at one time.
class AutoRateValue {
  final String band;

  /// QSOs per hour, or null while the band has less than
  /// [autoRateMinTime] in the history.
  final double? rate;

  /// The QSOs that the value counts.
  final int qsos;

  /// The time that the value covers: the window, or less after a band
  /// change or at the start of the history.
  final Duration covered;

  const AutoRateValue(this.band, this.rate, this.qsos, this.covered);
}

/// The history of logged QSOs and bands.
class AutoRateHistory {
  final _qsos = <String, AutoRateQso>{};
  final _bands = <AutoRateBandSpan>[];
  int? _lastNowMs;

  /// The logged QSOs, oldest first.
  List<AutoRateQso> get qsos => _qsos.values.toList()..sort((a, b) => a.timeMs.compareTo(b.timeMs));

  /// The band spans, oldest first.
  List<AutoRateBandSpan> get bands => List.unmodifiable(_bands);

  /// The `now_ms` of the last view, or null.
  int? get nowMs => _lastNowMs;

  /// Adds a view. A replay adds nothing. The history starts again (clear,
  /// then seed from the log of this view) when the view goes back in time
  /// by more than a minute (a clock step on bwpc), or after a gap of more
  /// than [_maxGap]: 75auto sends /state at least every 30 s, so a longer
  /// gap means the console missed views, and with them maybe QSOs.
  void add(AutoOpView view) {
    if (view.session?.source == 'replay') return;
    final now = view.nowMs;
    if (now == null || now <= 0) return;
    final prev = _lastNowMs;
    if (prev != null && (now < prev - 60000 || now - prev > _maxGap.inMilliseconds)) clear();
    final last = _lastNowMs;
    if (last != null && now < last) return;
    final lines = [...?view.log, if (view.current != null) view.current!];
    final band = view.station?.band ?? '';
    if (_bands.isEmpty && band.isNotEmpty) {
      _bands.add(AutoRateBandSpan(_seedStart(lines, band, now), band));
    } else if (band.isNotEmpty && _bands.last.band != band) {
      _bands.add(AutoRateBandSpan(now, band));
    }
    for (final l in lines) {
      if (!_isLogged(l)) continue;
      final t = l.timeMs!;
      final call = l.call ?? '';
      final b = l.band ?? '';
      _qsos['$t|$call|$b'] = AutoRateQso(t, call, b);
    }
    _lastNowMs = now;
    _prune(now);
  }

  void clear() {
    _qsos.clear();
    _bands.clear();
    _lastNowMs = null;
  }

  /// The first band span starts at the oldest line of the log that is on
  /// [band], when no newer line is on another band: 75auto was on the band
  /// at least since then. It starts no earlier than the window.
  int _seedStart(List<AutoOpLogLine> lines, String band, int now) {
    final sorted = lines.where((l) => l.timeMs != null && (l.band ?? '').isNotEmpty).toList()
      ..sort((a, b) => b.timeMs!.compareTo(a.timeMs!));
    var start = now;
    for (final l in sorted) {
      if (l.band != band) break;
      if (l.timeMs! < start) start = l.timeMs!;
    }
    final earliest = now - autoRateWindow.inMilliseconds;
    return start < earliest ? earliest : start;
  }

  void _prune(int now) {
    final cut = now - _keep.inMilliseconds;
    _qsos.removeWhere((_, q) => q.timeMs < cut);
    // Keep the newest span that starts before the cut: it gives the band
    // at the cut.
    while (_bands.length > 1 && _bands[1].startMs <= cut) {
      _bands.removeAt(0);
    }
  }

  /// The band at [t], or null before the history.
  String? bandAt(int t) {
    String? band;
    for (final s in _bands) {
      if (s.startMs > t) break;
      band = s.band;
    }
    return band;
  }

  /// The start of the band span that holds [t], or null.
  int? _spanStartAt(int t) {
    int? start;
    for (final s in _bands) {
      if (s.startMs > t) break;
      start = s.startMs;
    }
    return start;
  }

  /// The rate of the band at [t]: the QSOs on that band in the window
  /// before [t], per hour of the time on the band in that window.
  AutoRateValue? rateAt(int t) {
    final band = bandAt(t);
    final spanStart = _spanStartAt(t);
    if (band == null || spanStart == null) return null;
    final windowStart = t - autoRateWindow.inMilliseconds;
    final from = spanStart > windowStart ? spanStart : windowStart;
    final covered = Duration(milliseconds: t - from);
    var n = 0;
    for (final q in _qsos.values) {
      if (q.band == band && q.timeMs > from && q.timeMs <= t) n++;
    }
    if (covered < autoRateMinTime) return AutoRateValue(band, null, n, covered);
    return AutoRateValue(band, n * 3600000 / covered.inMilliseconds, n, covered);
  }

  /// The graph: one point each minute over [autoRateSpan] up to [now],
  /// for the times that have a rate.
  List<AutoRatePoint> points(int now) {
    final out = <AutoRatePoint>[];
    const step = 60000;
    final first = now - autoRateSpan.inMilliseconds;
    for (var t = first; t <= now; t += step) {
      final v = rateAt(t);
      if (v?.rate != null) out.add(AutoRatePoint(t, v!.band, v.rate!));
    }
    return out;
  }
}

bool _isLogged(AutoOpLogLine l) =>
    (l.action == 'log-qso' || l.action == 'logged') &&
    l.result != 'refused' &&
    l.result != 'failed' &&
    l.timeMs != null &&
    l.timeMs! > 0;

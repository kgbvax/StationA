import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/auto_op.dart';
import 'package:hf_console/store/auto_rate.dart';
import 'package:hf_console/ui/auto/auto_readouts.dart' show rateText;

const _t0 = 1795700000000;
const _min = 60000;

Map<String, dynamic> _qso(int t, String call, String band, {String action = 'log-qso', String result = 'logged'}) => {
      'id': t ~/ 1000,
      'time_ms': t,
      'rule': '',
      'action': action,
      'call': call,
      'band': band,
      'result': result,
      'cause': '',
      'gate_reason': '',
      'reason': '',
    };

AutoOpView _view(int now, String band, List<Map<String, dynamic>> log, {String source = 'live'}) =>
    AutoOpView.fromState({
      'now_ms': now,
      'session': {'state': 'running', 'source': source},
      'station': {'band': band},
      'log': log,
    })!;

void main() {
  group('AutoRateHistory', () {
    test('the rate counts the QSOs on the band in the window, per hour', () {
      final h = AutoRateHistory();
      h.add(_view(_t0, '20m', []));
      // 6 QSOs in 30 minutes on 20m: 12 per hour.
      for (var i = 1; i <= 30; i++) {
        final now = _t0 + i * _min;
        h.add(_view(now, '20m', [if (i % 5 == 0) _qso(now - 1000, 'K$i', '20m')]));
      }
      final v = h.rateAt(_t0 + 30 * _min)!;
      expect(v.band, '20m');
      expect(v.qsos, 6);
      expect(v.covered, autoRateWindow);
      expect(v.rate, closeTo(12, 0.01));
    });

    test('a QSO seen in many views counts once', () {
      final h = AutoRateHistory();
      final q = _qso(_t0 - 5 * _min, 'JA1ABC', '20m');
      for (var i = 0; i < 10; i++) {
        h.add(_view(_t0 + i * 15000, '20m', [q]));
      }
      expect(h.qsos.length, 1);
    });

    test('after a band change the rate is of the new band only, from the change', () {
      final h = AutoRateHistory();
      // One view each minute: 20m to minute 20, then 15m.
      final log = <Map<String, dynamic>>[_qso(_t0 + 10 * _min, 'A1', '20m'), _qso(_t0 + 19 * _min, 'A2', '20m')];
      for (var m = 0; m <= 31; m++) {
        final now = _t0 + m * _min;
        if (m == 31) log.add(_qso(_t0 + 30 * _min, 'B1', '15m'));
        h.add(_view(now, m <= 20 ? '20m' : '15m', log.where((q) => (q['time_ms'] as int) <= now).toList()));
        if (m == 24) {
          // Less than the least time on 15m: no value yet.
          final early = h.rateAt(now)!;
          expect(early.band, '15m');
          expect(early.rate, isNull);
        }
      }
      final v = h.rateAt(_t0 + 31 * _min)!;
      expect(v.band, '15m');
      expect(v.qsos, 1);
      expect(v.covered, const Duration(minutes: 10));
      expect(v.rate, closeTo(6, 0.01));
    });

    test('the first view seeds the band time from the log lines on the band', () {
      final h = AutoRateHistory();
      h.add(_view(_t0, '20m', [
        _qso(_t0 - 20 * _min, 'X', '40m'),
        {..._qso(_t0 - 15 * _min, '', '20m'), 'action': 'qsy', 'result': 'took-effect'},
        _qso(_t0 - 5 * _min, 'Y', '20m'),
      ]));
      final v = h.rateAt(_t0)!;
      expect(v.covered, const Duration(minutes: 15));
      expect(v.qsos, 1);
    });

    test('refused lines and other actions are no QSOs', () {
      final h = AutoRateHistory();
      h.add(_view(_t0, '20m', [
        _qso(_t0 - _min, 'A', '20m', result: 'refused'),
        _qso(_t0 - _min, 'B', '20m', action: 'call-station', result: 'took-effect'),
        _qso(_t0 - _min, 'C', '20m', action: 'logged', result: 'took-effect'),
      ]));
      expect(h.qsos.map((q) => q.call), ['C']);
    });

    test('a replay adds nothing, and a step back in time clears the history', () {
      final h = AutoRateHistory();
      h.add(_view(_t0, '20m', [_qso(_t0 - _min, 'A', '20m')], source: 'replay'));
      expect(h.nowMs, isNull);
      h.add(_view(_t0, '20m', [_qso(_t0 - _min, 'A', '20m')]));
      expect(h.qsos.length, 1);
      h.add(_view(_t0 - 10 * _min, '40m', []));
      expect(h.qsos, isEmpty);
      expect(h.bandAt(_t0 - 10 * _min), '40m');
    });

    test('a gap of more than 2 minutes in the views starts the history again', () {
      final h = AutoRateHistory();
      h.add(_view(_t0, '20m', [_qso(_t0 - _min, 'A', '20m')]));
      h.add(_view(_t0 + _min, '20m', []));
      // 10 minutes without a view, then a view on 40m with one QSO on 40m.
      h.add(_view(_t0 + 11 * _min, '40m', [
        {..._qso(_t0 + 3 * _min, '', '40m'), 'action': 'qsy', 'result': 'took-effect'},
        _qso(_t0 + 8 * _min, 'B', '40m'),
      ]));
      expect(h.qsos.map((q) => q.call), ['B']);
      final v = h.rateAt(_t0 + 11 * _min)!;
      expect(v.band, '40m');
      expect(v.covered, const Duration(minutes: 8));
      expect(v.qsos, 1);
    });

    test('the graph has one point each minute that has a rate, in the band of its time', () {
      final h = AutoRateHistory();
      h.add(_view(_t0, '20m', []));
      for (var i = 1; i <= 20; i++) {
        h.add(_view(_t0 + i * _min, i <= 10 ? '20m' : '17m', []));
      }
      final pts = h.points(_t0 + 20 * _min);
      // 20m from minute 5 to 10, 17m from minute 16 (5 minutes after 11).
      expect(pts.first.timeMs, _t0 + 5 * _min);
      expect(pts.first.band, '20m');
      expect(pts.last.band, '17m');
      expect(pts.where((p) => p.band == '17m').first.timeMs, _t0 + 16 * _min);
    });
  });

  group('rateText', () {
    test('no data, too little time, and a value', () {
      expect(rateText(null), ('?', 'no data yet'));
      expect(rateText(const AutoRateValue('15m', null, 0, Duration(minutes: 3))), ('–', '/h · 15m · 3 min'));
      expect(rateText(const AutoRateValue('20m', 12.4, 6, Duration(minutes: 30))), ('12', '/h · 20m · 30 min'));
    });
  });
}

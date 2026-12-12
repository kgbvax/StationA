import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/auto_op.dart';
import 'package:hf_console/ui/auto/auto_readouts.dart';

Map<String, dynamic> _entry(String periods, bool next,
        {int received = 5, int weight = 128, int occupied = 41, int tx = 67, int clear = 0, int best = 2140, int bestCost = 0, bool plan = true}) =>
    {
      'periods': periods, 'next': next, 'received_periods': received, 'weight_pct': weight,
      'occupied_pct': occupied, 'tx_cost_pct': tx, 'tx_clearance_hz': clear, 'best_hz': best,
      'best_cost_pct': bestCost, 'best_clearance_hz': 200, 'best_in_band_plan': plan,
    };

AutoOpStation? _station(Object? congestion, {int txDf = 1487}) {
  final view = AutoOpView.fromState({
    'seq': 1,
    'station': {'tx_df': txDf, if (congestion != null) 'congestion': congestion},
  });
  return view?.station;
}

void main() {
  test('station.congestion parses, and next and other pick the entries', () {
    final st = _station([_entry('odd', false, occupied: 35), _entry('even', true)]);
    expect(st!.congestion, hasLength(2));
    expect(st.nextCongestion!.periods, 'even');
    expect(st.nextCongestion!.txCostPct, 67);
    expect(st.otherCongestion!.occupiedPct, 35);
  });

  test('a congestion entry that is not an object makes the document malformed', () {
    expect(AutoOpView.fromState({'seq': 1, 'station': {'congestion': [1]}}), isNull);
  });

  test('BUSY shows the occupied share, the Tx occupancy and a clearer offset', () {
    expect(busyText(_station([_entry('even', true)])), ('41%', 'TX 67% → 2140'));
  });

  test('BUSY shows no offset when the Tx offset is the clearest', () {
    expect(busyText(_station([_entry('even', true, tx: 0, best: 1487)])), ('41%', 'TX 0%'));
    expect(busyText(_station([_entry('even', true, tx: 10, bestCost: 10)])), ('41%', 'TX 10%'));
  });

  test('BUSY without data', () {
    expect(busyText(null), ('?', 'no data'));
    expect(busyText(_station(null)), ('?', 'no data'));
    expect(busyText(_station(<Object>[])), ('?', 'no data'));
    expect(busyText(_station([_entry('even', true, received: 0, weight: 0)])), ('–', 'no RX yet'));
  });

  test('the BUSY tooltip names both periods, the Tx offset and the clearest offset', () {
    final tip = busyTip(_station([_entry('even', true), _entry('odd', false, occupied: 35, plan: false)]));
    expect(tip, contains('even periods, in which a reply goes out next: 41% occupied'));
    expect(tip, contains('odd periods: 35% occupied'));
    expect(tip, contains('67% occupancy at the Tx offset 1487 Hz'));
    expect(tip, contains('Clearest offset: 2140 Hz'));
    expect(tip, isNot(contains('parit')));
  });

  group('station.busy_maps', () {
    AutoOpStation? withMaps(Object? maps) =>
        AutoOpView.fromState({'seq': 1, 'station': {'busy_maps': maps}})?.station;

    test('parses, and next and other pick the maps', () {
      final st = withMaps([
        {'periods': 'odd', 'next': false, 'low_hz': 200, 'bin_hz': 50, 'occ_pct': [1, 2]},
        {'periods': 'even', 'next': true, 'low_hz': 200, 'bin_hz': 50, 'occupied_pct': 20, 'occ_pct': [0, 90, 40],
         'remote_occ_pct': [5, 6, 7], 'pick_low_hz': 300, 'pick_high_hz': 2900, 'width_hz': 50},
      ]);
      expect(st!.nextBusyMap!.periods, 'even');
      expect(st.nextBusyMap!.occPct, [0, 90, 40]);
      expect(st.nextBusyMap!.remoteOccPct, [5, 6, 7]);
      expect(st.nextBusyMap!.drawable, isTrue);
      expect(st.otherBusyMap!.remoteOccPct, isNull);
    });

    test('a missing key gives no maps, and a wrong list drops only that list', () {
      expect(withMaps(null)!.busyMaps, isNull);
      final st = withMaps([
        {'periods': 'even', 'next': true, 'low_hz': 200, 'bin_hz': 50, 'occ_pct': [1, 'x']},
      ]);
      expect(st!.nextBusyMap!.occPct, isNull);
      expect(st.nextBusyMap!.drawable, isFalse);
    });

    test('a map that is not an object makes the document malformed', () {
      expect(AutoOpView.fromState({'seq': 1, 'station': {'busy_maps': [1]}}), isNull);
    });
  });
}

import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/auto_op.dart';
import 'package:hf_console/ui/auto/auto_readouts.dart';

import '../../support/auto_op_fixtures.dart';

AutoOpView _view(Map<String, dynamic> station, {List<Map<String, dynamic>>? tx, List<Map<String, dynamic>>? decodes}) {
  final doc = busyAutoOpDoc();
  doc['station'] = {...(doc['station'] as Map<String, dynamic>), ...station};
  if (tx != null) doc['tx_lines'] = tx;
  if (decodes != null) doc['decodes'] = decodes;
  return AutoOpView.fromState(doc)!;
}

void main() {
  test('the lit chip quotes our message and the try count', () {
    final v = _view({'dx_call': 'VK9XQ', 'qso_stage': 'CALL', 'qso_stage_from': 'me', 'try_count': 2, 'repeat_count': 0},
        tx: [
          {'period_start_ms': 1, 'text': 'CQ DL2XYZ JO32'},
          {'period_start_ms': 2, 'text': 'VK9XQ DL2XYZ JO32'},
        ]);
    expect(qsoStageTip('CALL', AutoStageState.current, v),
        'CALL (the call with the locator): 75auto sent "VK9XQ DL2XYZ JO32". Call 2 without an answer.');
  });

  test('the lit chip quotes the decode of the DX station with its SNR and the repeat count', () {
    final v = _view({'dx_call': 'VK9XQ', 'qso_stage': 'RPT', 'qso_stage_from': 'dx', 'try_count': 1, 'repeat_count': 1},
        decodes: [
          {'period_start_ms': 5, 'snr': -14, 'text': 'DL2XYZ VK9XQ -11', 'call': 'VK9XQ', 'to_me': true},
          {'period_start_ms': 5, 'snr': -3, 'text': 'CQ K1ABC FN42', 'call': 'K1ABC', 'cq': true},
        ]);
    expect(qsoStageTip('RPT', AutoStageState.current, v),
        'RPT (the signal report): VK9XQ sent "DL2XYZ VK9XQ -11", -14 dB. Repeat 1 of the latest message.');
  });

  test('done, not reached, next, logged, no call, and stale data', () {
    final v = _view({'dx_call': 'VK9XQ', 'qso_stage': 'R+RPT', 'qso_stage_from': 'me', 'band': '20m'});
    expect(qsoStageTip('CALL', AutoStageState.done, v), 'CALL (the call with the locator): done with VK9XQ.');
    expect(qsoStageTip('RR73', AutoStageState.dark, v),
        'RR73 (RR73 or RRR, the end of the QSO): not reached with VK9XQ. Now at R+RPT.');
    final next = _view({'dx_call': 'VK9XQ', 'qso_stage': 'NEXT'});
    expect(qsoStageTip('CALL', AutoStageState.next, next), startsWith('CALL (the call with the locator): next.'));
    expect(qsoStageTip('RPT', AutoStageState.dark, next), 'RPT (the signal report): not reached with VK9XQ.');
    final log = _view({'dx_call': 'VK9XQ', 'qso_stage': 'LOG', 'band': '20m'});
    expect(qsoStageTip('LOG', AutoStageState.current, log),
        'LOG (the QSO in the log): the QSO with VK9XQ is in the log on 20m.');
    final none = _view({'dx_call': ''});
    expect(qsoStageTip('RPT', AutoStageState.dark, none), 'RPT (the signal report): no DX call.');
    expect(qsoStageTip('CALL', AutoStageState.done, v, live: false), endsWith('The data is not fresh, so this can be an old stage.'));
  });
}

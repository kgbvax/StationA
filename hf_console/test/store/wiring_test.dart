// wiring_test.dart — bus-wiring contract tests for the sat-rotator slots
// (U8) and the pol-ctrl slot (U11): the /cmd retention postures (KTD13 and
// its retained-steady-state contrast) and the value-key payload shapes
// (R3). Every panel consumer null-asserts on cmdRetain, so a missing entry
// is a crash, not a soft failure — pinned here.

import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/wiring.dart';

void main() {
  group('cmdRetain — sat rotator slots', () {
    test('both rotator slots are one-shot (non-retained)', () {
      expect(cmdRetain['muehle/uhf/az-rotator'], isFalse,
          reason: 'KTD13: a stale retained goto must never replay');
      expect(cmdRetain['muehle/uhf/el-rotator'], isFalse);
    });

    test('pol-ctrl is retained steady state (the Tier-2 polarization control)',
        () {
      // Polarization is a settable steady state — the ant-switch actuator
      // exception, the deliberate contrast with the one-shot rotators
      // (KTD13): a retained set_pol re-applies the last intent after a
      // controller reboot or broker reconnect.
      expect(cmdRetain['muehle/uhf/pol-ctrl'], isTrue);
    });

    test('hf slots keep their existing retention posture', () {
      expect(cmdRetain['muehle/hf/rotator'], isFalse);
      expect(cmdRetain['muehle/hf/ant-ctrl'], isTrue);
      expect(cmdRetain.containsKey('muehle/power/master'), isFalse); // site mains: out of scope (HA)
    });
  });

  group('expectedSlots — sat rotator slots', () {
    test('both rotator slots are monitored (silent reporting)', () {
      expect(expectedSlots, contains('muehle/uhf/az-rotator'));
      expect(expectedSlots, contains('muehle/uhf/el-rotator'));
    });

    test('the decommissioned PTS pan/tilt slot is no longer monitored', () {
      // pelcobridge2 (muehle/uhf/rotator) is retired: listing it would put a
      // permanent 'silent' row on the faults bar.
      expect(expectedSlots, isNot(contains('muehle/uhf/rotator')));
    });
  });

  group('power slots — antennas plug + shack PC', () {
    test('both are monitored', () {
      expect(expectedSlots, contains('muehle/power/antennas'));
      expect(expectedSlots, contains('muehle/power/shack-pc'));
    });

    test('antennas set_power is retained steady state, like the PSU plug', () {
      expect(cmdRetain['muehle/power/antennas'], isTrue);
      expect(cmdRetain['muehle/power/psu-13v8'], isTrue);
    });

    test('shack-pc sleep is one-shot', () {
      expect(cmdRetain['muehle/power/shack-pc'], isFalse,
          reason: 'a retained sleep would re-sleep the PC on every wake');
      expect(jsonDecode(shackPcSleepPayload()), {'action': 'sleep'});
      expect(cmdTopic('power/shack-pc'), 'muehle/power/shack-pc/cmd');
    });

    test('set_power carries on/off under the value key', () {
      expect(jsonDecode(powerSetPayload('off')), {'action': 'set_power', 'value': 'off'});
    });
  });

  group('power-seq phase sets', () {
    test('start is accepted in idle and standby only', () {
      expect(powerSeqStartablePhases, {'idle', 'standby'});
    });

    test('transition phases exclude the steady states', () {
      expect(powerSeqTransitionPhases,
          {'starting', 'stopping', 'entering_standby', 'waking'});
      for (final p in ['idle', 'running', 'standby']) {
        expect(powerSeqTransitionPhases, isNot(contains(p)));
      }
    });
  });

  group('sat rotator payload builders', () {
    test('goto carries degrees under the value key', () {
      final payload = jsonDecode(satRotatorGotoPayload(45.0)) as Map<String, dynamic>;
      expect(payload, {'action': 'goto', 'value': '45.0'});
    });

    test('goto fractional degrees survive round-trip', () {
      final payload = jsonDecode(satRotatorGotoPayload(12.5)) as Map<String, dynamic>;
      expect(payload['value'], '12.5');
    });

    test('stop has no argument', () {
      expect(jsonDecode(satRotatorStopPayload()), {'action': 'stop'});
    });

    test('radio park_radio carries no value (the bridge owns the target)', () {
      expect(jsonDecode(uhfRadioParkPayload()), {'action': 'park_radio'});
    });

    test('park has no argument (the bridge owns the position)', () {
      expect(jsonDecode(satRotatorParkPayload()), {'action': 'park'});
      expect(vhfRotator.parkPayload, isNotNull);
      expect(hfRotator.parkPayload, isNull);
    });

    test('cmdTopic addresses the uhf slots', () {
      expect(cmdTopic('uhf/az-rotator'), 'muehle/uhf/az-rotator/cmd');
      expect(cmdTopic('uhf/el-rotator'), 'muehle/uhf/el-rotator/cmd');
    });
  });

  group('pol-ctrl payload builders', () {
    test('set_pol carries the phase under the value key', () {
      final payload = jsonDecode(setPolPayload('cl')) as Map<String, dynamic>;
      expect(payload, {'action': 'set_pol', 'value': 'cl'});
    });

    test('set_pol passes each vocabulary value through verbatim', () {
      for (final pol in ['h', 'v', 'cl', 'cr']) {
        expect(jsonDecode(setPolPayload(pol)), {'action': 'set_pol', 'value': pol});
      }
    });

    test('cmdTopic addresses the pol-ctrl slot', () {
      expect(cmdTopic('uhf/pol-ctrl'), 'muehle/uhf/pol-ctrl/cmd');
    });
  });

  group('cmdRetain — UHF radio slot (receive-only)', () {
    test('muehle/uhf/radio is one-shot (non-retained)', () {
      expect(cmdRetain['muehle/uhf/radio'], isFalse,
          reason: 'KTD6: a stale queued audio/monitor demand must never '
              're-fire after a bridge restart');
    });

    test('the radio slot is expected (monitored when silent)', () {
      expect(expectedSlots, contains('muehle/uhf/radio'));
    });
  });

  group('UHF radio payload builders (receive-only action set)', () {
    test('the five actions carry no value — the action name is the intent',
        () {
      expect(jsonDecode(uhfRadioAudioOnPayload()), {'action': 'audio_on'});
      expect(jsonDecode(uhfRadioAudioOffPayload()), {'action': 'audio_off'});
      expect(jsonDecode(uhfRadioPowerOnPayload()), {'action': 'power_on'});
      expect(jsonDecode(uhfRadioMonitorOnPayload()), {'action': 'monitor_on'});
      expect(jsonDecode(uhfRadioMonitorOffPayload()),
          {'action': 'monitor_off'});
    });

    // The control builders (set_freq/set_mode/arm/disarm/ptt) are deleted,
    // not stubbed: any attempt to re-add a caller is a compile error, and
    // the analyzer is the guard here — the bridge rejects those actions
    // regardless (TestControlActionsRejected Go-side).

    test('cmdTopic addresses the radio slot', () {
      expect(cmdTopic('uhf/radio'), 'muehle/uhf/radio/cmd');
    });
  });

  group('antenna mode (hf/ant-mode)', () {
    test('retained one-shot like hf/ant-ctrl, and expected', () {
      // antmode clears its /cmd after applying, so a retained request is
      // applied once (even across an antmode restart) and never replayed.
      expect(cmdRetain['muehle/hf/ant-mode'], isTrue);
      expect(expectedSlots, contains('muehle/hf/ant-mode'));
    });

    test('payload builders follow the slot contract, with ts', () {
      // ts bounds a request retained while antmode is dead to antmode's
      // 30 s window — it must never apply hours later.
      final t = DateTime.utc(2026, 10, 22, 18, 0, 0, 123, 456);
      const ts = '2026-10-22T18:00:00Z';
      expect(jsonDecode(antModePayload('storm', now: t)), {'action': 'set_ant_mode', 'value': 'storm', 'ts': ts});
      expect(jsonDecode(antModePayload('normal', now: t)), {'action': 'set_ant_mode', 'value': 'normal', 'ts': ts});
      expect(jsonDecode(antModeReparkPayload(now: t)), {'action': 'repark', 'ts': ts});
      expect(jsonDecode(antModeDismissPayload(now: t)), {'action': 'dismiss_suggestion', 'ts': ts});
    });

    test('ts is UTC RFC 3339 from a local time, and defaults to now', () {
      final local = DateTime(2026, 1, 2, 3, 4, 5);
      expect(antModeTs(local), '${local.toUtc().toIso8601String().substring(0, 19)}Z');
      final now = DateTime.parse(jsonDecode(antModeReparkPayload())['ts'] as String);
      expect(now.isUtc, isTrue);
      expect(DateTime.now().toUtc().difference(now).inSeconds.abs(), lessThan(5));
    });

    test('the maintenance nudge is a set_az tagged with the override', () {
      expect(jsonDecode(rotatorAzOverridePayload(95)), {'action': 'set_az', 'az': 95.0, 'override': 'maintenance'});
      // The plain aim carries no override.
      expect(jsonDecode(rotatorAzPayload(95)), isNot(contains('override')));
    });
  });

  group('radio select_rx', () {
    test('payload is the shared {action, value} shape', () {
      expect(jsonDecode(radioSelectRxPayload('rx_a')), {'action': 'select_rx', 'value': 'rx_a'});
    });

    test('toggle: RX A goes to ANT 1, everything else to RX A', () {
      expect(toggledRxInput('rx_a'), 'ant1');
      expect(toggledRxInput('ant1'), 'rx_a');
      expect(toggledRxInput('ant2'), 'rx_a');
      expect(toggledRxInput(null), 'rx_a');
    });

    test('radio commands are not retained', () {
      expect(cmdRetain['muehle/hf/radio'], isFalse);
    });
  });

  group('75auto slot (muehle/hf/auto-op)', () {
    test('its commands are one-shot (non-retained)', () {
      expect(cmdRetain['muehle/hf/auto-op'], isFalse, reason: '75auto drops a retained command');
    });

    test('it is optional, not expected: 75auto is off by default and bwpc sleeps', () {
      expect(optionalSlots, contains('muehle/hf/auto-op'));
      expect(expectedSlots, isNot(contains('muehle/hf/auto-op')));
    });
  });

  group('power-seq auto_start and chain', () {
    test('auto_start carries the requester under value', () {
      expect(jsonDecode(powerSeqAutoStartPayload('hf-console-0123456789abcdef')), {
        'action': 'auto_start',
        'value': {'requester': 'hf-console-0123456789abcdef'},
      });
    });

    test('the station start stays a plain start, without a requester', () {
      expect(jsonDecode(powerSeqStartPayload()), {'action': 'start'});
    });

    test('the chain steps are the rows of the page, in order', () {
      expect(powerSeqChainSteps, ['station', 'bwpc', 'aethersdr', 'wsjtx', '75auto']);
    });

    test('chain parses from the power-seq state', () {
      final c = PowerSeqChain.fromState({
        'phase': 'running',
        'chain': {'state': 'failed', 'step': 'aethersdr', 'fault': 'rigctl: RPRT -1', 'requester': 'dev-a', 'ts': 1795703561},
      })!;
      expect([c.state, c.step, c.fault, c.requester], ['failed', 'aethersdr', 'rigctl: RPRT -1', 'dev-a']);
      expect(c.failed, isTrue);
      expect(c.ready, isFalse);
    });

    test('a state without a chain object, or with a chain of the wrong type, has no chain', () {
      expect(PowerSeqChain.fromState({'phase': 'idle'}), isNull);
      expect(PowerSeqChain.fromState({'chain': 'ready'}), isNull);
      expect(PowerSeqChain.fromState(null), isNull);
    });

    test('two chain records with the same fields are equal; a new ts is a new record', () {
      PowerSeqChain c(Object ts) =>
          PowerSeqChain.fromState({'chain': {'state': 'ready', 'step': '75auto', 'requester': 'a', 'ts': ts}})!;
      expect(c(1), c(1));
      expect(c(1), isNot(c(2)));
    });
  });

  test('antennaChoosePayload carries band and port under choose', () {
    expect(jsonDecode(antennaChoosePayload('40m', 'port6')), {
      'choose': {'band': '40m', 'port': 'port6'},
    });
  });

  test('antennaMap names port3 the Vertical', () {
    expect(antennaMap['port3'], 'Vertical');
  });

  group('bandAntennaPorts mirrors antennaselect band_policy', () {
    // Parse `key = "v"` / `key = ["a", "b"]` lines of one [section].
    Map<String, List<String>> section(List<String> lines, String name) {
      final out = <String, List<String>>{};
      var inside = false;
      for (final raw in lines) {
        final line = raw.split('#').first.trim();
        if (line.startsWith('[')) {
          inside = line == '[$name]';
          continue;
        }
        if (!inside || !line.contains('=')) continue;
        final i = line.indexOf('=');
        final k = line.substring(0, i).trim();
        final vals = RegExp(r'"([^"]*)"').allMatches(line.substring(i + 1)).map((m) => m[1]!).toList();
        out[k] = vals;
      }
      return out;
    }

    test('every band, its default, alternates and the fallback match', () {
      final lines = File('../antennaselect/config.example.toml').readAsLinesSync();
      final wiring = section(lines, 'wiring_map').map((k, v) => MapEntry(v.first, k)); // resource -> port
      final bands = section(lines, 'band_policy.bands');
      final alternates = section(lines, 'band_policy.alternates');
      final fallback = section(lines, 'band_policy')['fallback']!.first;

      final expected = <String, List<String>>{};
      bands.forEach((resource, bs) {
        for (final b in bs) {
          expected[b] = [wiring[resource]!];
        }
      });
      alternates.forEach((band, rs) => expected[band]!.addAll(rs.map((r) => wiring[r]!)));

      expect(bandAntennaPorts, expected);
      expect(bandAntennaFallback, [wiring[fallback]!]);
    });
  });
}

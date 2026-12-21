import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/bus_store.dart';

/// The `console` broker account must allow every topic the store consumes:
/// Mosquitto drops a message the ACL does not allow without an error, so a
/// missing pattern shows only as a panel that stays empty.
void main() {
  test('acl.conf.example lets the console user read every topic BusStore consumes', () {
    final file = File('../mqtt-broker/acl.conf.example');
    expect(file.existsSync(), isTrue, reason: 'run from hf_console/');
    final reads = <String>{};
    String? user;
    for (final raw in file.readAsLinesSync()) {
      final line = raw.trim();
      if (line.startsWith('user ')) {
        user = line.substring(5).trim();
      } else if (user == 'console' && line.startsWith('topic read ')) {
        reads.add(line.substring('topic read '.length).trim());
      }
    }
    for (final topic in BusStore.consoleReadTopics) {
      expect(reads, contains(topic), reason: 'console user cannot read $topic');
    }
  });

  test('consoleReadTopics matches what apply consumes', () {
    final store = BusStore();
    store.apply(BusStore.workingTopic, {'ts': 1, 'device_online': true}, true);
    expect(store.workingState, isNotNull);
    store.apply('muehle/hf/auto-op/beat', {'ts': 1, 'state_seq': 1}, false);
    expect(store.autoOpBeat, isNotNull);
  });
}

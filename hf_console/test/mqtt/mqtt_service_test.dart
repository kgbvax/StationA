import 'dart:convert';

import 'package:clock/clock.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mqtt_client/mqtt_client.dart';
import 'package:hf_console/mqtt/mqtt_service.dart';
import 'package:hf_console/store/bus_store.dart';

import '../support/fake_mqtt_service.dart';

/// A client whose connect always fails, recording disconnect() calls.
class _FailingClient extends MqttClient {
  _FailingClient(String id) : super('broker.invalid', id);
  int disconnects = 0;

  @override
  Future<MqttClientConnectionStatus?> connect([String? username, String? password]) async {
    throw NoConnectionException('refused');
  }

  @override
  void disconnect() => disconnects++;
}

// Ingestion-batch semantics (review T2): the `updates` listener is
// broker-bound, so the batch path is exercised through the ingest test seam.
// The guarantee: one bad payload in a batch must not take out the messages
// after it, and the rejection is counted, never thrown.
void main() {
  test('a failed connect disconnects the dead client and detaches its callbacks', () async {
    final clients = <_FailingClient>[];
    final svc = MqttService(BusStore(), clientFactory: (host, port, id) {
      final c = _FailingClient(id);
      clients.add(c);
      return c;
    });
    await svc.connect(host: 'broker.invalid', port: 1883, username: 'u', password: 'p', clientId: 'c1');
    expect(clients, hasLength(1));
    expect(clients.single.disconnects, 1,
        reason: 'disconnect() stops the keep-alive ping timer the library armed before the handshake');
    expect(clients.single.onDisconnected, isNull);
    expect(clients.single.onConnected, isNull);
    expect(svc.connected.value, isFalse);
    svc.dispose();
  });

  test('one bad payload does not abort the rest of its batch', () {
    final store = BusStore();
    final svc = MqttService(store);

    svc.ingest('muehle/hf/pa/state', utf8.encode('{"mode": "operate"}'));
    svc.ingest('muehle/hf/pa/state', utf8.encode('garbage'));
    svc.ingest('muehle/hf/radio/state', utf8.encode('{"freq_hz": 14236000}'));

    expect(store.slots['muehle/hf/pa']?.state?['mode'], 'operate');
    expect(store.slots['muehle/hf/radio']?.state?['freq_hz'], 14236000);
    expect(store.malformedPayloads, 1);
  });

  test('the chase /state is not decoded and notifies only once, the slot stays online', () {
    final store = BusStore();
    final svc = MqttService(store);
    const state = 'muehle/hf/chase/state';
    svc.ingest('muehle/hf/chase/status', utf8.encode('online'));
    var notified = 0;
    store.addListener(() => notified++);

    svc.ingest(state, utf8.encode('{"ranked": [1]}'), retained: true);
    svc.ingest(state, utf8.encode('{"ranked": [2]}'));
    expect(store.slots['muehle/hf/chase']?.state, isEmpty);
    expect(store.slots['muehle/hf/chase']?.isOnline, isTrue);
    expect(notified, 1);

    // An empty retained /state still clears the slot.
    svc.ingest(state, const []);
    expect(store.slots['muehle/hf/chase']?.state, isNull);
    expect(notified, 2);
  });

  test('raw non-JSON bytes decode with allowMalformed and are dropped', () {
    final store = BusStore();
    final svc = MqttService(store);

    svc.ingest('muehle/hf/pa/state', [0xff, 0xfe, 0x00]);

    expect(store.slots['muehle/hf/pa']?.state, isNull);
    expect(store.malformedPayloads, 1);
  });

  group('a lost /state of 75auto', () {
    const beat = 'muehle/hf/auto-op/beat';
    const state = 'muehle/hf/auto-op/state';
    List<int> doc(int seq) => utf8.encode(jsonEncode({'seq': seq, 'ts': '2026-11-30T09:00:00Z'}));
    List<int> beatOf(int seq) => utf8.encode(jsonEncode({'state_seq': seq}));

    test('a beat with a higher state_seq fetches the retained /state once per interval', () {
      var now = DateTime.utc(2026, 11, 30, 9);
      withClock(Clock(() => now), () {
        final store = BusStore();
        final svc = FakeMqttService(store);
        svc.ingest(state, doc(811));
        svc.ingest(beat, beatOf(811));
        expect(svc.briefSubscriptions, isEmpty);
        // /state 812 is lost; the beats name it.
        svc.ingest(beat, beatOf(812));
        expect(svc.briefSubscriptions, [state]);
        now = now.add(const Duration(seconds: 2));
        svc.ingest(beat, beatOf(812));
        expect(svc.briefSubscriptions, hasLength(1), reason: 'one fetch per interval');
        // The retained copy brings 812; the beats agree again.
        svc.ingest(state, doc(812), retained: true);
        expect(store.autoOp?.seq, 812);
        now = now.add(MqttService.refetchInterval);
        svc.ingest(beat, beatOf(812));
        expect(svc.briefSubscriptions, hasLength(1));
      });
    });

    test('no fetch without a /state, and a down link fetches later', () {
      final store = BusStore();
      final svc = FakeMqttService(store);
      svc.ingest(beat, beatOf(5));
      expect(svc.briefSubscriptions, isEmpty, reason: 'no view to be behind');
      svc.ingest(state, doc(4));
      svc.linkUp = false;
      svc.ingest(beat, beatOf(5));
      expect(svc.briefSubscriptions, isEmpty);
      svc.linkUp = true;
      svc.ingest(beat, beatOf(5));
      expect(svc.briefSubscriptions, [state]);
    });

    test('a lower state_seq after a 75auto restart fetches too', () {
      final store = BusStore();
      final svc = FakeMqttService(store);
      svc.ingest(state, doc(5000));
      // 75auto restarted; its /state seq 1 is lost.
      svc.ingest(beat, beatOf(1));
      expect(svc.briefSubscriptions, [state]);
    });
  });
}

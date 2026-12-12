import 'package:flutter_test/flutter_test.dart';
import 'package:hf_console/store/credential_store.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  final key = 'ab' * 32;

  test('a normal build carries no seed', () {
    expect(buildSeed.values.every((v) => v.isEmpty), isTrue);
  });

  test('the seed replaces stored values once', () async {
    SharedPreferences.setMockInitialValues({'mqtt_host': 'myhost'});
    final store = CredentialStore();
    await store.seedFromBuild({
      'mqtt_host': 'scmino',
      'mqtt_port': '1883',
      'mqtt_user': 'hf',
      'mqtt_password': 'pw',
      'auto_op_key': key,
    });
    final v = await store.readAll();
    expect(v['mqtt_host'], 'scmino');
    expect(v['mqtt_port'], '1883');
    expect(v['mqtt_user'], 'hf');
    expect(v['mqtt_password'], 'pw');
    expect(await store.readAutoOpKey(), isNotNull);
  });

  test('a value entered after the seed stays', () async {
    SharedPreferences.setMockInitialValues({});
    final store = CredentialStore();
    final seed = {'mqtt_host': 'scmino', 'auto_op_key': key};
    await store.seedFromBuild(seed);
    await store.writeAll({'mqtt_host': 'other'});
    await store.writeAutoOpKey('cd' * 32);
    await store.seedFromBuild(seed);
    expect((await store.readAll())['mqtt_host'], 'other');
    expect((await store.readAutoOpKey())!.first, 0xcd);
  });

  test('a changed seed applies again', () async {
    SharedPreferences.setMockInitialValues({});
    final store = CredentialStore();
    await store.seedFromBuild({'mqtt_host': 'scmino'});
    await store.writeAll({'mqtt_host': 'other'});
    await store.seedFromBuild({'mqtt_host': 'scmino2'});
    expect((await store.readAll())['mqtt_host'], 'scmino2');
  });
}

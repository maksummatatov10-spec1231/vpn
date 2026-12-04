import 'dart:convert';
import 'dart:io';

import '../lib/bridge.dart';

// Exercise the actual Dart bridge with the same Windows helper shipped in the
// bundle, starting with a pre-existing catalog beyond the isolate threshold.
Future<void> main(List<String> args) async {
  if (!Platform.isWindows || args.length != 1) {
    throw ArgumentError('Expected the packaged Windows helper path.');
  }
  final appData = Platform.environment['APPDATA'];
  if (appData == null || !Platform.environment.containsKey('ORBIT_BOOT_TEST')) {
    throw StateError('Use an isolated APPDATA directory for this test.');
  }
  final profileDir = await Directory('$appData/OrbitVPN').create(recursive: true);
  final file = File('${profileDir.path}/profiles.json');
  if (await file.exists()) throw StateError('Test directory already contains profiles.');

  final servers = <Json>[
    for (var i = 0; i < 900; i++)
      {'id': 'synthetic-$i', 'name': 'Тестовый профиль $i', 'host': 'node-$i.example.test', 'port': 443},
  ];
  final saved = <String, dynamic>{
    'groups': [{'id': 'synthetic', 'name': 'Тестовая группа', 'servers': servers}],
    'selected': 'synthetic-899',
  };
  final text = jsonEncode(saved);
  if (text.length < 32768) throw StateError('Fixture is too small.');
  await file.writeAsString(text);

  Future<void> checkLoad(Bridge bridge, String selected) async {
    final result = await bridge.call('load') as Json;
    final rows = (result['groups'] as List).single['servers'] as List;
    if (rows.length != 900 || rows.last['name'] != 'Тестовый профиль 899' || result['selected'] != selected) {
      throw StateError('Persisted catalog was not restored correctly.');
    }
    if (await bridge.call('status') is! Json) throw StateError('Status unavailable.');
  }

  final first = await Bridge.start(helperPath: args.single);
  try {
    await checkLoad(first, 'synthetic-899');
    saved['selected'] = 'synthetic-0';
    if (await first.call('save', saved) != true) throw StateError('Catalog was not saved.');
  } finally {
    await first.close();
    await first.process.exitCode.timeout(const Duration(seconds: 10));
  }
  final second = await Bridge.start(helperPath: args.single);
  try {
    await checkLoad(second, 'synthetic-0');
  } finally {
    await second.close();
    await second.process.exitCode.timeout(const Duration(seconds: 10));
  }
  stdout.writeln('Windows startup and restart with 900 saved profiles passed.');
}

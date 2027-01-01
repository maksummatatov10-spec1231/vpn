import 'dart:convert';

import 'package:file_selector/file_selector.dart';

import 'bridge.dart';

const profileFileBytes = 2 * 1024 * 1024;
const maxProfileFiles = 32;

/// Parse each file with the normal backend validation. A corrupt file should
/// not discard good profiles from the same selection.
Future<({List<Json> profiles, int skipped, int failedFiles})> importProfileFiles(
  Engine engine, List<XFile> files,
) async {
  if (files.length > maxProfileFiles) {
    throw const FormatException('Можно выбрать до 32 файлов за раз.');
  }
  final profiles = <Json>[];
  var skipped = 0, failedFiles = 0, bytesRead = 0;
  for (final file in files) {
    try {
      final size = await file.length();
      if (size > profileFileBytes || bytesRead + size > 8 * 1024 * 1024) {
        failedFiles++;
        continue;
      }
      final bytes = await file.readAsBytes();
      if (bytes.length > profileFileBytes || bytesRead + bytes.length > 8 * 1024 * 1024) {
        failedFiles++;
        continue;
      }
      bytesRead += bytes.length;
      final response = await engine.call('import', {
        'text': utf8.decode(bytes),
        'openvpn': file.name.toLowerCase().endsWith('.ovpn'),
        'subscription': false,
      }) as Json;
      profiles.addAll((response['profiles'] as List).cast<Json>());
      skipped += response['skipped'] as int? ?? 0;
    } on Exception {
      failedFiles++;
    }
  }
  return (profiles: profiles, skipped: skipped, failedFiles: failedFiles);
}

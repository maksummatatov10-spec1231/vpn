import 'dart:convert';

import 'package:file_selector/file_selector.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:orbit_vpn/bridge.dart';
import 'package:orbit_vpn/file_import.dart';

class ImportFixture implements Engine {
  @override
  Future<dynamic> call(String path,[Json body=const {}]) async {
    expect(path,'import');
    expect(body['subscription'],false);
    final value=jsonDecode(body['text'] as String);
    if (value is List) return {'profiles':value,'skipped':1};
    return {'profiles':[value],'skipped':0};
  }
  @override
  Future<void> close() async {}
}

void main() {
  XFile file(String name,String text) => XFile.fromData(Uint8List.fromList(utf8.encode(text)),name:name);
  test('Import accepts multiple JSON documents; a bad file does not discard the others',()async{
    final batch=await importProfileFiles(ImportFixture(),[
      file('one.json','{"name":"A"}'),file('bad.json','not json'),
      file('two.json','[{"name":"B"},{"name":"C"}]'),
    ]);
    expect(batch.profiles.map((p)=>p['name']),['A','B','C']);
    expect(batch.failedFiles,1);
    expect(batch.skipped,1);
  });
}

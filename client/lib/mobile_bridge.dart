import 'dart:convert';
import 'package:flutter/services.dart';
import 'bridge.dart';
import 'bridge_json.dart';

class MobileBridge implements Engine {
  static const _channel = MethodChannel('orbit/android');
  @override
  Future<dynamic> call(String path,[Json body=const {}]) async {
    try {
      final payload = switch(path){'save'||'import'||'connect'=>await encodeBridgeJson(body), _=>jsonEncode(body)};
      final response=await _channel.invokeMethod<String>(path,payload);
      if (response==null) return null;
      return await decodeBridgeJson(response);
    } on PlatformException catch(e) { throw StateError(e.message??'Ошибка Android VPN'); }
  }
  // Closing the activity does not stop a foreground VPN service.
  @override
  Future<void> close() async {}
}

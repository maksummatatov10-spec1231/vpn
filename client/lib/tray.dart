import 'dart:async';
import 'dart:io';
import 'package:flutter/services.dart';
import 'bridge.dart';

class OrbitTray {
  static const _channel=MethodChannel('orbit/tray');
  bool get enabled=>Platform.isWindows;
  void listen(Future<dynamic> Function(String,dynamic) handler) {
    if (enabled) _channel.setMethodCallHandler((m)=>handler(m.method,m.arguments));
  }
  void update(Json data) { if (enabled) unawaited(_send(data)); }
  Future<void> _send(Json data) async { try {await _channel.invokeMethod<void>('state',data);} on MissingPluginException { /* Widget tests. */ }}
  void dispose() {if(enabled) _channel.setMethodCallHandler(null);}
}

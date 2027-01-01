import 'dart:convert';
import 'dart:isolate';

// Define the isolate closures here, outside the bridge's async methods. Dart
// can capture more than the variables named in a closure (including sockets or
// pending futures). These helpers scope the message to plain JSON data only.
Future<String> encodeBridgeJson(Map<String, dynamic> data) =>
    Isolate.run(() => jsonEncode(data));

Future<dynamic> decodeBridgeJson(String data) async => data.length >= 32768
    ? await Isolate.run(() => jsonDecode(data))
    : jsonDecode(data);

import 'dart:async';
import 'dart:convert';
import 'dart:io';

typedef Json = Map<String, dynamic>;

abstract interface class Engine {
  Future<dynamic> call(String path, [Json body]);
  Future<void> close();
}

class Bridge implements Engine {
  Bridge._(this.process, this.url, this.token);
  final Process process;
  final String url, token;
  final HttpClient _http = HttpClient()..findProxy = (_) => 'DIRECT';

  static Future<Bridge> start() async {
    if (!Platform.isWindows) {
      throw StateError('Сетевой движок пока доступен только для Windows.');
    }
    final executable = File(Platform.resolvedExecutable).parent.uri.resolve('orbit-helper.exe');
    final p = await Process.start(executable.toFilePath(), const []);
    final handshake = Completer<Json>();
    final errors = StringBuffer();
    p.stderr.transform(utf8.decoder).listen((s) { if (errors.length < 1024) errors.write(s); });
    p.stdout.transform(utf8.decoder).transform(const LineSplitter()).listen((line) {
      if (handshake.isCompleted) return;
      try { handshake.complete(jsonDecode(line) as Json); }
      catch (_) { handshake.completeError(StateError('Движок вернул неверный ответ.')); }
    }, onError: (Object e) { if (!handshake.isCompleted) handshake.completeError(e); });
    unawaited(p.exitCode.then((_) {
      if (!handshake.isCompleted) handshake.completeError(StateError(errors.isEmpty ? 'Движок завершил работу.' : errors.toString().trim()));
    }));
    try {
      final h = await handshake.future.timeout(const Duration(seconds: 8));
      final uri = Uri.parse(h['url'] as String);
      if (uri.scheme != 'http' || uri.host != '127.0.0.1' || uri.port != 49273) {
        throw StateError('Неверный адрес локального движка.');
      }
      return Bridge._(p, uri.toString(), h['token'] as String);
    } catch (_) { await p.stdin.close(); p.kill(); rethrow; }
  }

  @override
  Future<dynamic> call(String path, [Json body = const {}]) async {
    final req = await _http.postUrl(Uri.parse('$url/api/$path'));
    req.headers.set('X-Orbit-Token', token);
    req.headers.contentType = ContentType.json;
    req.write(jsonEncode(body));
    final response = await req.close().timeout(const Duration(seconds: 135), onTimeout: () {
      req.abort(); throw TimeoutException('Движок не ответил вовремя.');
    });
    final result = jsonDecode(await response.transform(utf8.decoder).join());
    if (response.statusCode != 200) throw StateError((result as Json)['error']?.toString() ?? 'Ошибка движка.');
    return result;
  }

  @override
  Future<void> close() async {
    try { await call('exit').timeout(const Duration(seconds: 4)); }
    finally { _http.close(force: true); await process.stdin.close(); }
  }
}

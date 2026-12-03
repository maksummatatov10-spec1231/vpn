import 'dart:async';

import 'bridge.dart';

class Quality {
  Quality({required this.samples, required this.elapsed, required this.method, this.reason = ''});
  factory Quality.read(Json data) => Quality(
    samples: (data['samples'] as List<dynamic>).cast<int?>(),
    elapsed: data['elapsed'] as int,
    method: data['method'] as String,
    reason: data['reason'] as String? ?? '',
  );
  final List<int?> samples;
  final int elapsed;
  final String method, reason;
  List<int> get replies => samples.whereType<int>().toList()..sort();
  int get successful => samples.whereType<int>().length;
  int? get median { final a = replies; return a.isEmpty ? null : (a[(a.length - 1) ~/ 2] + a[a.length ~/ 2]) ~/ 2; }
  int get jitter { final a = replies; return a.isEmpty ? 0 : a.last - a.first; }
  double get score => (median ?? 1 << 30) + .7 * jitter + .08 * elapsed / (samples.isEmpty ? 1 : samples.length);
  int compare(Quality other) { final reliability = other.successful.compareTo(successful); return reliability == 0 ? score.compareTo(other.score) : reliability; }
  String get label => switch (method) { 'get' => 'Proxy GET', 'head' => 'Proxy HEAD', 'icmp' => 'ICMP', _ => 'TCP' };
  String get detail => '$label · $successful/${samples.length} ответов · ${elapsed} мс на проверку${successful > 1 ? ' · разброс $jitter мс' : ''}${reason.isEmpty ? '' : '\n$reason'}';
}

class ScanTicket {
  final _cancel = Completer<void>();
  bool get cancelled => _cancel.isCompleted;
  Future<void> get stop => _cancel.future;
  void cancel() { if (!cancelled) _cancel.complete(); }
}

typedef Candidate = ({Json group, Json server});
const proxyMethods = {'get', 'head'};
String probeMethod(Json server, String preference) {
  final protocol = server['protocol'], network = (server['network'] as String? ?? '').toLowerCase();
  if (protocol == 'openvpn') {
    if (proxyMethods.contains(preference) || preference == 'auto') return network.startsWith('tcp') ? 'tcp' : 'icmp';
  }
  if (preference == 'auto') return protocol == 'hysteria' || network == 'kcp' || network == 'hysteria' ? 'get' : 'tcp';
  return preference;
}

// Independent pools keep slow HTTPS startup from stalling reachable TCP nodes.
Future<void> scanPool<T>(List<T> work, int concurrency, ScanTicket ticket, Future<void> Function(T) run) async {
  var next = 0;
  await Future.wait(List.generate(concurrency.clamp(0,work.length).toInt(), (_) async {
    while (!ticket.cancelled && next < work.length) { await run(work[next++]); }
  }));
}

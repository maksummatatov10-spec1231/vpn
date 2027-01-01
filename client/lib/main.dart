import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:ui' show AppExitResponse;

import 'package:file_selector/file_selector.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'bridge.dart';
import 'file_import.dart';
import 'qr.dart';
import 'quality.dart';
import 'mobile_bridge.dart';
import 'tray.dart';
import 'orbit_art.dart';

void main() => runApp(const OrbitApp());

const brand = Color(0xff365ad6);
const muted = Color(0xff67718b);

class OrbitApp extends StatefulWidget {
  const OrbitApp({super.key, this.engine, this.mobile});
  final Engine? engine;
  final bool? mobile;
  @override
  State<OrbitApp> createState() => _OrbitAppState();
}

class _OrbitAppState extends State<OrbitApp> {
  ThemeMode mode = ThemeMode.system;
  ThemeData theme(Brightness b) => ThemeData(
    fontFamily: Platform.isWindows ? 'Segoe UI' : null,
    colorScheme: ColorScheme.fromSeed(seedColor: brand, brightness: b),
    scaffoldBackgroundColor: b == Brightness.light ? const Color(0xfff3f6fc) : const Color(0xff121a29),
    useMaterial3: true,
    inputDecorationTheme: const InputDecorationTheme(border: OutlineInputBorder(borderRadius: BorderRadius.all(Radius.circular(13)))),
  );
  @override
  Widget build(BuildContext context) => MaterialApp(
    debugShowCheckedModeBanner: false,
    title: 'Orbit VPN', theme: theme(Brightness.light), darkTheme: theme(Brightness.dark), themeMode: mode,
    home: Dashboard(engine: widget.engine, mobile: widget.mobile ?? Platform.isAndroid, theme: (s) => setState(() => mode = ThemeMode.values.byName(s))),
  );
}

class Dashboard extends StatefulWidget {
  const Dashboard({super.key, this.engine, required this.theme, required this.mobile});
  final Engine? engine;
  final bool mobile;
  final ValueChanged<String> theme;
  @override
  State<Dashboard> createState() => _DashboardState();
}

class _DashboardState extends State<Dashboard> with WidgetsBindingObserver {
  Engine? engine;
  Timer? poll;
  Future<void> writes = Future.value();
  final List<Json> groups = [];
  final Map<String, ValueNotifier<({Quality? result, bool pending})>> quality = {};
  final scan = ValueNotifier<({String label, int done, int total})?>(null);
  ScanTicket? scanTicket;
  Timer? saveTimer, scanPaint;
  bool dirty = false, polling = false, foreground = true;
  List<({Json group, Json? server})>? visibleCache;
  final tray = OrbitTray();
  bool trayProfilesDirty=true;
  final search = TextEditingController();
  String selected = '', page = 'servers', query = '', theme = 'system', mode = 'auto', ua = '', pingMode = 'auto';
  String testUrl = 'https://www.gstatic.com/generate_204';
  bool autoSelect = false, autoConnect = false, busy = false, loading = true, exiting = false;
  String? startupError;
  Json status = {};
  int sequence = 0;

  String id() => '${DateTime.now().microsecondsSinceEpoch}-${sequence++}';
  List<dynamic> servers(Json g) => g['servers'] as List<dynamic>;
  ColorScheme get colors => Theme.of(context).colorScheme;
  bool get dark => Theme.of(context).brightness == Brightness.dark;
  Color get secondary => dark ? const Color(0xffaeb6d0) : muted;
  Color get surface => dark ? const Color(0xff1a2538) : Colors.white;
  Iterable<Json> get all => groups.expand((g) => servers(g).cast<Json>());
  Json? groupFor(String key) { for (final g in groups) { if (servers(g).any((s) => s['id'] == key)) return g; } return null; }
  Json? get current { for (final s in all) { if (s['id'] == (connected ? status['active'] : selected)) return s; } return null; }
  bool get connected => status['active'] != null && status['active'] != '';

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    unawaited(boot());
  }
  @override
  void dispose() {
    poll?.cancel(); saveTimer?.cancel(); scanPaint?.cancel(); scanTicket?.cancel();
    for(final n in quality.values) { n.dispose(); }
    scan.dispose(); search.dispose(); tray.dispose(); WidgetsBinding.instance.removeObserver(this); super.dispose();
  }
  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    foreground = state == AppLifecycleState.resumed;
    if (widget.mobile && !foreground) flushSave();
    if (widget.mobile && foreground) unawaited(refreshStatus());
  }
  Future<void> refreshStatus() async {
    final backend=engine;
    if (!mounted || backend==null || busy || exiting || polling || loading) return;
    polling = true;
    try {
      final next=await backend.call('status') as Json;
      if (mounted && !busy && !mapEquals(status,next)) {setState(() => status=next);updateTray();}
    } catch (_) { /* Preserve the last reported status. */ }
    finally {polling=false;}
  }
  @override
  Future<AppExitResponse> didRequestAppExit() async {
    if (exiting) return AppExitResponse.exit;
    exiting = true;
    scanTicket?.cancel();
    flushSave();
    await writes;
    try { await engine?.close(); } catch (_) { /* The bridge also observes EOF on its parent pipe. */ }
    return AppExitResponse.exit;
  }

  Future<void> boot() async {
    try {
      engine = widget.engine ?? (widget.mobile ? MobileBridge() : await Bridge.start());
      final data = await engine!.call('load') as Json?;
      status = await engine!.call('status') as Json;
      if (!mounted) return;
      if (data != null) {
        groups.addAll((data['groups'] as List<dynamic>).cast<Json>());
        selected = data['selected'] as String? ?? '';
        theme = data['theme'] as String? ?? 'system'; mode = data['mode'] as String? ?? 'auto';
        ua = data['ua'] as String? ?? ''; pingMode = data['pingMode'] as String? ?? 'auto';
        testUrl = data['testUrl'] as String? ?? testUrl;
        autoSelect = data['autoSelect'] == true; autoConnect = data['autoConnect'] == true;
        if (widget.mobile && mode!='auto' && mode!='tun') mode='auto';
        widget.theme(theme);
      }
      poll = Timer.periodic(const Duration(seconds: 1), (_) {
        if (widget.mobile ? foreground : connected) unawaited(refreshStatus());
      });
      tray.listen(onTray);
      updateTray();
    } catch (e) { startupError = clean(e); }
    if (!mounted) return;
    setState(() => loading = false);
    if (startupError == null && !connected && autoConnect && (current != null || (autoSelect && all.isNotEmpty)) && (status['installed'] == true || current?['protocol'] == 'openvpn')) {
      unawaited(toggle());
    }
  }

  String clean(Object e) => e.toString().replaceFirst(RegExp(r'^(Bad state|FormatException|TimeoutException):\s*'), '');
  void notice(String text) { if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text))); }
  void change(VoidCallback action, {bool structural = true}) {
    if (!mounted) return;
    setState(() {action(); if (structural) { visibleCache=null;trayProfilesDirty=true;}});
    if (engine == null || startupError != null) return;
    dirty = true;
    saveTimer?.cancel();
    saveTimer = Timer(const Duration(milliseconds: 220),flushSave);
    updateTray();
  }
  void flushSave() {
    saveTimer?.cancel();
    if (!dirty || engine==null) return;
    dirty=false;
    // Queue a single bridge invocation; Bridge encodes large snapshots on an isolate.
    writes = writes.then((_) async {
      final state = <String,dynamic>{'groups':groups,'selected':selected,'theme':theme,'mode':mode,
        'autoSelect':autoSelect,'autoConnect':autoConnect,'ua':ua,'pingMode':pingMode,'testUrl':testUrl};
      try { await engine!.call('save',state); } catch(e) { notice(clean(e)); }
    });
  }
  ValueNotifier<({Quality? result,bool pending})> metric(String id) => quality.putIfAbsent(id,()=>ValueNotifier((result:null,pending:false)));
  void updateTray() {
    if (!tray.enabled || widget.engine!=null) return;
    final choice=current;
    tray.update({'connected':connected, 'name':choice?['name']??'Сервер не выбран','mode':mode,'routing':groupFor(selected)?['routing']!=false,
      'selected':selected, 'autoSelect':autoSelect, if(trayProfilesDirty) 'groups':[for(final g in groups) if(servers(g).isNotEmpty) {'name':g['name'],'servers':[for(final s in servers(g)) {'id':s['id'],'name':s['name']}]}]});
    trayProfilesDirty=false;
  }
  Future<dynamic> onTray(String action, dynamic value) async {
    if (!mounted) return null;
    switch(action) {
      case 'toggle': await toggle();
      case 'auto':
      case 'select':
        if (busy || scanTicket!=null || engine==null) return null;
        final automatic=action=='auto';
        final key=automatic?selected:value as String;
        if (!automatic && groupFor(key)==null) return null;
        final reconnect=connected;
        if (reconnect) {
          await toggle();
          if (!mounted || connected) return null;
        }
        change(() {autoSelect=automatic;selected=key;},structural:false);
        if (reconnect) await toggle();
      case 'mode': if (!busy) change(()=>mode=value as String,structural:false);
      case 'routing': final g=groupFor(selected);if(g!=null) await groupAction(g,'routing');
      case 'import': await importDialog(group:groupFor(selected),clipboardOnly:true);
      case 'exit': await didRequestAppExit();
    }
    return null;
  }

  Future<String?> prompt(String title, String label, {String initial = '', int lines = 1}) async {
    var value = initial;
    return showDialog<String>(context: context, builder: (ctx) => AlertDialog(
      title: Text(title), content: SizedBox(width: 470, child: TextFormField(initialValue: initial, onChanged: (s) => value=s,
        autofocus: true, minLines: lines, maxLines: lines, decoration: InputDecoration(labelText: label, alignLabelWithHint: lines>1),
        onFieldSubmitted: lines==1 ? (_) { if (value.trim().isNotEmpty) Navigator.pop(ctx,value.trim()); } : null)),
      actions: [TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('Отмена')), FilledButton(onPressed: () { if (value.trim().isNotEmpty || initial.isNotEmpty) Navigator.pop(ctx,value.trim()); }, child: const Text('Готово'))],
    ));
  }

  Future<bool> confirm(String title, String body) async => await showDialog<bool>(context: context, builder: (ctx) => AlertDialog(
    title: Text(title), content: Text(body), actions: [TextButton(onPressed: () => Navigator.pop(ctx,false), child: const Text('Отмена')), FilledButton(onPressed: () => Navigator.pop(ctx,true), child: const Text('Подтвердить'))],
  )) ?? false;

  Future<void> addGroup() async {
    final name = await prompt('Новая группа', 'Название группы');
    if (name == null || name.isEmpty) return;
    change(() { groups.add({'id':id(), 'name':name,'routing':true,'open':true,'servers':<dynamic>[]}); page='servers'; });
  }

  Future<void> importDialog({Json? group, Json? replace, bool clipboardOnly=false}) async {
    if (engine == null || startupError != null) return;
    final type = clipboardOnly?'clipboard':await showDialog<String>(context: context, builder: (ctx) => SimpleDialog(title: Text(replace == null ? 'Добавить серверы' : 'Заменить профиль'), children: [
      for (final (kind,icon,label) in [('text',Icons.content_paste,'Вставить ссылку, TXT или JSON'),('file',Icons.description_outlined,replace!=null?'Открыть файл профиля':widget.mobile?'Выбрать файлы JSON / TXT':'Выбрать файлы JSON / TXT / OVPN'),('qr',Icons.qr_code_2,'Открыть изображение QR'),('url',Icons.link,'Открытая HTTPS-подписка')])
        SimpleDialogOption(onPressed: () => Navigator.pop(ctx,kind), child: ListTile(leading: Icon(icon), title: Text(label), contentPadding: EdgeInsets.zero)),
    ]));
    if (!mounted || type == null) return;
    try {
      String? text;
      final List<Json> profiles;
      var isUrl=false, skipped=0, failedFiles=0;
      if (type=='file') {
        final filters=[XTypeGroup(label:'Файлы профилей', extensions:['json','txt',if(!widget.mobile)'ovpn'], mimeTypes:['application/json','text/plain','application/octet-stream'])];
        final List<XFile> files;
        if (replace==null) {
          files=await openFiles(acceptedTypeGroups:filters);
        } else {
          final file=await openFile(acceptedTypeGroups:filters);
          files=file==null?<XFile>[]:[file];
        }
        if (files.isEmpty || !mounted) return;
        final batch=await importProfileFiles(engine!,files);
        profiles=batch.profiles; skipped=batch.skipped; failedFiles=batch.failedFiles;
        if (profiles.isEmpty) throw const FormatException('В выбранных файлах нет поддерживаемых профилей. Лимит: 2 МБ на файл, 8 МБ суммарно.');
      } else {
        if (type=='qr') {
          final file=await openFile(acceptedTypeGroups:[const XTypeGroup(label:'Изображения',extensions:['png','jpg','jpeg','bmp'],mimeTypes:['image/*'])]);
          if (file==null) return;
          if (await file.length()>10*1024*1024) throw const FormatException('Файл слишком большой.');
          text=await compute(decodeQr,await file.readAsBytes());
        } else if (type=='url') {text=await prompt('Подписка','https://…');}
        else if (clipboardOnly) {text=(await Clipboard.getData(Clipboard.kTextPlain))?.text;if(text==null||text.trim().isEmpty){notice('Буфер обмена пуст.');return;}}
        else {final clip=(await Clipboard.getData(Clipboard.kTextPlain))?.text??'';if(!mounted)return;text=await prompt('Импорт профиля','Ссылка, TXT или JSON',initial:clip.length<100000?clip:'',lines:5);}
        if (!mounted || text==null || text.trim().isEmpty) return;
        text=text.trim();
        isUrl=type=='url' || (text.startsWith('https://') && !text.contains(RegExp(r'\s')));
        final result=await engine!.call('import',{'text':text,'subscription':isUrl,'userAgent':(group?['ua'] as String?)?.isNotEmpty==true?group!['ua']:ua}) as Json;
        profiles=(result['profiles'] as List<dynamic>).cast<Json>();
        skipped=result['skipped'] as int? ?? 0;
      }
      if (replace != null && profiles.length != 1) throw const FormatException('Для замены нужен ровно один профиль.');
      if (!mounted) return;
      if (group == null && groups.isNotEmpty) {
        group = await showDialog<Json>(context: context, builder: (ctx) => SimpleDialog(title: const Text('Выберите группу'), children: [
          for (final g in groups) SimpleDialogOption(onPressed: () => Navigator.pop(ctx,g), child: Text(g['name'] as String)),
        ]));
        if (group == null) return;
      }
      if (isUrl && replace == null && group != null && group['subscription'] != null && group['subscription'] != text) {
        if (!await confirm('Сменить подписку группы?', 'Профили из прежней подписки станут обычными профилями. Для новой подписки будет доступно обновление.')) return;
      }
      change(() {
        final target = group ?? {'id':id(),'name':'Мои серверы','routing':true,'open':true,'servers':<dynamic>[]};
        if (group == null) groups.add(target);
        if (replace != null) { final key=replace['id'] as String; replace..clear()..addAll(profiles.single)..['id']=key; metric(key).value=(result:null,pending:false); }
        else {
          if (isUrl && target['subscription'] != text) {
            for (final old in servers(target).cast<Json>()) { old.remove('subscribed'); }
            target['subscription']=text;
          }
          for (final p in profiles) {
            servers(target).add({...p,'id':id(), if(isUrl) 'subscribed':true});
          }
        }
        target['open']=true; page='servers'; if (selected.isEmpty && servers(target).isNotEmpty) selected=servers(target).first['id'] as String;
      });
      notice('Импортировано: ${profiles.length}${skipped==0?'':' · пропущено профилей: $skipped'}${failedFiles==0?'':' · не прочитано файлов: $failedFiles'}');
    } catch (e) { notice(clean(e)); }
  }

  Future<Quality?> measure(Candidate candidate, {String? method, int attempts=3, bool quiet=false, ScanTicket? ticket}) async {
    final s=candidate.server;
    final key=s['id'] as String;
    final n=metric(key);
    if (!mounted || n.value.pending || ticket?.cancelled==true) return null;
    n.value=(result:n.value.result,pending:true);
    final selectedMethod=method??manualProbeMethod(s,pingMode);
    final profileRoute=proxyMethods.contains(selectedMethod) && checksProfileRoute(candidate);
    final started=Stopwatch()..start();
    Future<Quality> check(String checking) async {
      final body=<String,dynamic>{'host':s['host'],'port':s['port'],'method':checking,'url':testUrl,'attempts':attempts,
        if(proxyMethods.contains(checking)) ...{'config':s['config'],'profileRoute':profileRoute}};
      final e=engine!;
      final raw=(e is Bridge ? await e.request('ping',body,cancel:ticket?.signal) : await e.call('ping',body)) as Json;
      return Quality.read(raw,balanced:hasBalancer(s));
    }
    try {
      final result=await check(selectedMethod);
      if (!mounted || ticket?.cancelled==true) return null;
      n.value=(result:result,pending:false);
      if (!quiet) notice(result.median==null?'${s['name']} · ${result.reason.isEmpty?'нет ответа':result.reason}':'${s['name']} · ${result.label} · ${result.median} мс · ${result.successful}/${result.samples.length}');
      return result;
    } catch(e) {
      if (mounted && ticket?.cancelled!=true) {
        final reason=clean(e);
        n.value=(result:Quality(samples:List<int?>.filled(attempts,null),elapsed:started.elapsedMilliseconds,method:selectedMethod,reason:reason,balanced:hasBalancer(s),profileRoute:profileRoute),pending:false);
        if(!quiet) notice(reason);
      }
      return null;
    } finally { if (mounted && n.value.pending) n.value=(result:n.value.result,pending:false); }
  }

  Future<List<({Candidate candidate, Quality value})>> runScan(List<({Candidate candidate,String method})> jobs, ScanTicket ticket, String label, {int attempts=3}) async {
    var done=0;
    final results=<({Candidate candidate,Quality value})>[];
    if (mounted) scan.value=(label:label,done:0,total:jobs.length);
    Future<void> run(({Candidate candidate,String method}) item) async {
      final result=await measure(item.candidate,method:item.method,ticket:ticket,quiet:true,attempts:attempts);
      if (!mounted || ticket.cancelled) return;
      done++;
      if (result!=null && result.successful>0) results.add((candidate:item.candidate,value:result));
      scanPaint ??=Timer(const Duration(milliseconds:100),(){scanPaint=null;if(mounted && !ticket.cancelled && scanTicket==ticket) scan.value=(label:label,done:done,total:jobs.length);});
    }
    await Future.wait([scanPool(jobs.where((j)=>!proxyMethods.contains(j.method)).toList(),32,ticket,run),
      scanPool(jobs.where((j)=>proxyMethods.contains(j.method)).toList(),widget.mobile?1:6,ticket,run)]);
    scanPaint?.cancel();scanPaint=null;
    results.sort((a,b){final cmp=a.value.compare(b.value);return cmp!=0?cmp:(a.candidate.server['id'] as String).compareTo(b.candidate.server['id'] as String);});
    return results;
  }
  Iterable<Candidate> candidates(Iterable<Json> selectedGroups) sync* {
    for(final g in selectedGroups) { for(final s in servers(g).cast<Json>()) {yield (group:g,server:s);} }
  }
  Future<void> groupPing([Json? g]) async {
    if (scanTicket!=null || busy) {notice('Проверка уже идёт.');return;}
    final list=candidates(g==null?groups:[g]).toList();
    if (list.isEmpty) { notice('Нет серверов для проверки.'); return; }
    final ticket=ScanTicket();scanTicket=ticket;
    try {
      final replies=await runScan([for(final c in list) (candidate:c,method:manualProbeMethod(c.server,pingMode))],ticket,'Проверка группы',attempts:1);
      if (!ticket.cancelled) notice('Ответили ${replies.length} из ${list.length} серверов');
    } finally {if(scanTicket==ticket) scanTicket=null; if(mounted) scan.value=null;}
  }
  bool compatible(Candidate c) => c.server['protocol']=='openvpn' ? !widget.mobile && (mode=='auto'||mode=='openvpn') : mode!='openvpn';
  Future<void> toggle() async {
    if (busy || engine == null || startupError != null) return;
    if (scanTicket!=null) {notice('Дождитесь проверки или отмените её.');return;}
    if (!connected && current == null && (!autoSelect || all.isEmpty)) { notice('Сначала импортируйте и выберите сервер.'); return; }
    setState(() => busy = true);
    ScanTicket? ticket;
    try {
      if (connected) { final s=await engine!.call('disconnect') as Json; if (mounted) {setState(() => status=s);updateTray();} return; }
      var server=current;
      if (autoSelect) {
        final list=candidates(groups).where(compatible).toList();
        if(list.isEmpty) throw StateError('Нет профилей для выбранного режима.');
        if(status['installed']!=true && list.every((c)=>c.server['protocol']!='openvpn') && !await ensureCore()) return;
        ticket=ScanTicket();scanTicket=ticket;
        final ranked=await runScan([
          for(final c in list) (candidate:c,method:checksProfileRoute(c)?'head':probeMethod(c.server,'auto')),
        ],ticket,'Автовыбор · все группы');
        if (ticket.cancelled || !mounted) return;
        final openvpn=ranked.where((r)=>r.candidate.server['protocol']=='openvpn' && r.value.successful>=2).firstOrNull;
        final balanced=ranked.where((r)=>checksProfileRoute(r.candidate) && r.value.successful>=2).toList();
        final winners=ranked.where((r)=>r.candidate.server['protocol']!='openvpn' && !checksProfileRoute(r.candidate) && r.value.successful>=2).take(8).toList();
        if(winners.isNotEmpty && status['installed']!=true && openvpn==null) await ensureCore();
        final verified=status['installed']==true && winners.isNotEmpty ? await runScan([for(final r in winners) (candidate:r.candidate,method:'head')],ticket,'Автовыбор · через Xray') : <({Candidate candidate,Quality value})>[];
        if (ticket.cancelled || !mounted) return;
        final checked=[...balanced,...verified.where((r)=>r.value.successful>=2)]..sort((a,b)=>a.value.compare(b.value));
        final best=checked.firstOrNull??openvpn;
        if(best==null) {
          final selectedCandidate=list.where((c)=>c.server['id']==server?['id']).firstOrNull;
          if(selectedCandidate==null) throw StateError('Автовыбор не получил стабильных ответов. Выберите профиль вручную.');
          final connectAnyway=await confirm('Автовыбор не получил стабильных ответов','Попробовать подключить выбранный профиль «${selectedCandidate.server['name']}» с его правилами? Проверка сайтов не подтвердила доступность.');
          if(!connectAnyway || ticket.cancelled || !mounted) return;
          server=selectedCandidate.server;
        } else {
          server=best.candidate.server;
          notice('Автовыбор: ${server['name']} · ${best.value.median} мс');
        }
        if(groupFor(server['id'] as String)==null) throw StateError('Профиль изменился во время проверки.');
      }
      if (server == null || !mounted) return;
      if (server['protocol']!='openvpn' && status['installed']!=true && !await ensureCore()) return;
      if (!mounted) return;
      final key=server['id'] as String;
      final result=await engine!.call('connect',{'id':key,if(widget.mobile) 'name':server['name'],'config':server['config'],'routing':groupFor(key)?['routing'] != false,'mode':mode}) as Json;
      if (mounted) change(() { selected=key; status=result['status'] as Json; },structural:false);
    } catch (e) { notice(clean(e)); }
    finally { if(ticket!=null && scanTicket==ticket) scanTicket=null; if (mounted) {scan.value=null;setState(() => busy=false);} }
  }
  Future<bool> ensureCore() async {
    if (!await confirm('Установить Xray?', 'Orbit скачает закреплённую версию Xray и проверит контрольную сумму.')) return false;
    final s=await engine!.call('install') as Json;if (!mounted) return false;setState(() => status=s);return true;
  }

  Future<void> refresh(Json group) async {
    final url = group['subscription'] as String?;
    if (url == null || engine == null) return;
    final active = status['active'];
    if (servers(group).any((s) => s['subscribed']==true && s['id']==active)) {
      notice('Сначала отключите сервер подписки.'); return;
    }
    try {
      final result=await engine!.call('import', {'text':url,'subscription':true,'userAgent':(group['ua'] as String?)?.isNotEmpty==true ? group['ua'] : ua}) as Json;
      if (!mounted || !groups.contains(group) || group['subscription'] != url) return;
      if (servers(group).any((s) => s['subscribed']==true && s['id']==status['active'])) {
        notice('Сначала отключите сервер подписки.'); return;
      }
      final incoming=(result['profiles'] as List<dynamic>).cast<Json>();
      change(() {
        final rows=servers(group);
        final old=rows.where((s)=>s['subscribed']==true).cast<Json>().toList();
        final oldIDs={for(final s in old) jsonEncode(s['config']):s['id'] as String};
        final replacement=<Json>[];
        for (final s in incoming) {
          final key=oldIDs.remove(jsonEncode(s['config']))??id();
          replacement.add({...s,'id':key,'subscribed':true});
        }
        rows.removeWhere((s)=>s['subscribed']==true);rows.addAll(replacement);
        if (old.any((s)=>s['id']==selected) && !rows.any((s)=>s['id']==selected)) selected=replacement.first['id'] as String;
      });
      notice('Подписка обновлена: ${incoming.length}${result['skipped']==0?'':' · пропущено: ${result['skipped']}'}');
    } catch (e) { notice(clean(e)); }
  }

  Future<void> groupAction(Json g,String action) async {
    final position=groups.indexOf(g);
    switch (action) {
      case 'add': await importDialog(group:g);
      case 'refresh': await refresh(g);
      case 'copy': await Clipboard.setData(ClipboardData(text:g['subscription'] as String)); notice('Ссылка скопирована.');
      case 'rename': final s=await prompt('Переименовать группу','Название',initial:g['name'] as String); if (s!=null && s.isNotEmpty) change(() => g['name']=s);
      case 'agent': final s=await prompt('User-Agent группы','Оставьте пустым для общего значения',initial:g['ua'] as String? ?? ''); if (s!=null) change(() => g['ua']=s);
      case 'routing': change(() => g['routing']=g['routing']==false); if (connected) notice('Правила изменятся при следующем подключении.');
      case 'up': if (position>0) change(() => groups.insert(position-1,groups.removeAt(position)));
      case 'down': if (position<groups.length-1) change(() => groups.insert(position+1,groups.removeAt(position)));
      case 'clear':
      case 'delete':
        if (groupFor(status['active'] as String? ?? '')==g) {notice('Сначала отключите активный сервер.'); return;}
        if (await confirm(action=='clear'?'Очистить группу?':'Удалить группу?', 'Все профили в группе «${g['name']}» будут удалены.')) {
          change(() { if(groupFor(selected)==g) selected=''; if(action=='clear') {servers(g).clear();} else {groups.remove(g);} });
        }
    }
  }

  Future<void> chooseProbe(Json g,Json s) async {
    final method=await showDialog<String>(context:context,builder:(ctx)=>SimpleDialog(
      title:const Text('Метод проверки'),
      children:[
        for(final (id,title) in [
          ('icmp','ICMP · эхо-ответ сервера'),
          ('tcp','TCP · соединение с портом'),
          if(s['protocol']!='openvpn') ...[
            ('head','HTTPS HEAD · через прокси'),
            ('get','HTTPS GET · через прокси'),
          ],
        ]) SimpleDialogOption(onPressed:()=>Navigator.pop(ctx,id),child:Text(title)),
      ],
    ));
    if(mounted && method!=null) await measure((group:g,server:s),method:method);
  }

  Future<void> serverAction(Json g,Json s,String action) async {
    final list=servers(g); final idx=list.indexOf(s);
    final locked=status['active']==s['id'];
    switch (action) {
      case 'ping': await measure((group:g,server:s));
      case 'pingMethod': await chooseProbe(g,s);
      case 'rename': final name=await prompt('Переименовать сервер','Название',initial:s['name'] as String); if (name!=null && name.isNotEmpty) change(() => s['name']=name);
      case 'replace': if (locked) {notice('Сначала отключите сервер.'); return;} await importDialog(group:g,replace:s);
      case 'up': if (idx>0) change(() => list.insert(idx-1,list.removeAt(idx)));
      case 'down': if (idx<list.length-1) change(() => list.insert(idx+1,list.removeAt(idx)));
      case 'move':
        final dest=await showDialog<Json>(context:context,builder:(ctx)=>SimpleDialog(title:const Text('Переместить в группу'),children:[for(final target in groups.where((x)=>x!=g)) SimpleDialogOption(onPressed:()=>Navigator.pop(ctx,target),child:Text(target['name'] as String))]));
        if(dest!=null) change(() {list.remove(s);s.remove('subscribed');servers(dest).add(s);dest['open']=true;});
      case 'delete':
        if (locked) { notice('Сначала отключите сервер.'); return; }
        if (await confirm('Удалить сервер?', 'Профиль «${s['name']}» будет удалён.')) change(() {list.remove(s); if(selected==s['id']) selected='';});
    }
  }

  Widget menuItem(String key,IconData icon,String title) => _SideItem(icon:icon,label:title,active:page==key,onTap:()=>setState(()=>page=key));
  Widget caption(String text) => Text(text,style:TextStyle(color:secondary,fontSize:11,fontWeight:FontWeight.w800,letterSpacing:1.45));
  Widget heading(String title,String subtitle) => Column(crossAxisAlignment:CrossAxisAlignment.start,children:[
    Text(title,style:TextStyle(fontSize:38,fontWeight:FontWeight.w800,letterSpacing:-1.8,color:colors.onSurface)),
    const SizedBox(height:2),Text(subtitle,style:TextStyle(fontSize:14,color:secondary)),
  ]);
  Widget sidebar() => Container(width:210,color:const Color(0xff10192a),padding:const EdgeInsets.fromLTRB(16,28,16,24),child:Column(children:[
    Padding(padding:const EdgeInsets.only(left:4,bottom:38),child:Row(children:[const _Logo(),const SizedBox(width:10),const Expanded(child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[Text('Orbit VPN',maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(fontSize:19,fontWeight:FontWeight.w800,color:Colors.white)),Text('Сетевой клиент',maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(color:Color(0xff96a9c7),fontSize:11))]))])),
    const Align(alignment:Alignment.centerLeft,child:Padding(padding:EdgeInsets.only(left:12,bottom:10),child:Text('УПРАВЛЕНИЕ',style:TextStyle(color:Color(0xff9aacc9),fontSize:10,fontWeight:FontWeight.w800,letterSpacing:1.7)))),
    menuItem('servers',Icons.dns_outlined,'Серверы'),const SizedBox(height:5),
    menuItem('settings',Icons.settings_outlined,'Настройки'),const SizedBox(height:5),
    menuItem('about',Icons.info_outline,'О программе'),
    const Spacer(),
    const Divider(height:24,color:Color(0xff28374e)),
    const Row(children:[SizedBox(width:7),Icon(Icons.desktop_windows_outlined,size:15,color:Color(0xff97aed0)),SizedBox(width:9),Expanded(child:Text('Windows · Orbit 0.2',overflow:TextOverflow.ellipsis,style:TextStyle(color:Color(0xffa9b9d0),fontSize:11)))]),
  ]));
  Widget panel(Widget child,{EdgeInsetsGeometry? padding}) => Container(decoration:BoxDecoration(color:surface,borderRadius:BorderRadius.circular(16),border:Border.all(color:colors.outlineVariant.withValues(alpha:.58))),padding:padding,child:child);
  List<(String,String)> groupActions(Json g) => [('add','Добавить серверы'),if(g['subscription']!=null)...[('refresh','Обновить подписку'),('copy','Копировать URL')],('rename','Переименовать'),('agent','User-Agent группы'),('routing',g['routing']==false?'Включить маршрутизацию':'Выключить маршрутизацию'),('up','Переместить выше'),('down','Переместить ниже'),('clear','Очистить группу'),('delete','Удалить группу')];
  Widget pop(List<(String,String)> commands,ValueChanged<String> action) => PopupMenuButton<String>(padding:EdgeInsets.zero,tooltip:'Действия',onSelected:action,itemBuilder:(_)=>[for(final (id,title) in commands) PopupMenuItem(value:id,child:Text(title))]);
  Widget tag(String text,{required Color hue,Color? background}) => Container(padding:const EdgeInsets.symmetric(horizontal:9,vertical:5),decoration:BoxDecoration(color:background??hue.withValues(alpha:.13),borderRadius:BorderRadius.circular(7)),child:Text(text,maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(color:hue,fontSize:11,fontWeight:FontWeight.w800)));
  Widget latency(String id,{required ValueChanged<String?> onProbe}) => ValueListenableBuilder(valueListenable:metric(id),builder:(context,state,_) {
    final result=state.result;
    if(state.pending) return const Tooltip(message:'Идёт проверка',child:Padding(padding:EdgeInsets.all(7),child:SizedBox.square(dimension:14,child:CircularProgressIndicator(strokeWidth:2))));
    if(result==null) return IconButton(tooltip:'Проверить пинг',onPressed:()=>onProbe(null),icon:const Icon(Icons.speed,size:19));
    final ms=result.median;
    final badge=tag(ms==null?'${result.label} · нет ответа':'${result.label} · $ms мс',hue:ms==null?colors.error:dark?const Color(0xff8ae2cd):const Color(0xff117358));
    return Tooltip(message:result.detail,child:InkWell(onTap:()=>showDialog<void>(context:context,builder:(ctx)=>AlertDialog(
      title:Text(ms==null?'${result.label} · нет ответа':'${result.label} · $ms мс'),content:Text(result.detail),
      actions:[TextButton(onPressed:()=>Navigator.pop(ctx),child:const Text('Закрыть')),
        TextButton(onPressed:(){Navigator.pop(ctx);onProbe(result.method);},child:const Text('Повторить'))],
    )),borderRadius:BorderRadius.circular(7),child:badge));
  });
  String profileSubtitle(Json server) {
    if(hasBalancer(server)) return 'XRAY · БАЛАНСИРОВЩИК';
    return '${server['protocol']}  ·  ${server['network']}  ·  ${server['security']}'.toUpperCase();
  }
  Widget serverRow(Json g,Json s) {
    final key=s['id'] as String;
    final active=key==selected;
    return Material(key:ValueKey('server-$key'),color:active?(dark?const Color(0xff283c62):const Color(0xffe9f0ff)):surface,child:InkWell(
      onTap:()=>change(()=>selected=key,structural:false),
      child:Container(decoration:BoxDecoration(border:Border(bottom:BorderSide(color:colors.outlineVariant.withValues(alpha:.36)),left:BorderSide(color:active?colors.primary:Colors.transparent,width:3))),padding:const EdgeInsets.fromLTRB(13,0,6,0),child:Row(children:[
        Container(width:34,height:34,decoration:BoxDecoration(color:colors.primary.withValues(alpha:.1),borderRadius:BorderRadius.circular(9)),child:Icon(active?Icons.radio_button_checked:Icons.language_rounded,size:17,color:colors.primary)),const SizedBox(width:10),
        Expanded(child:Column(mainAxisAlignment:MainAxisAlignment.center,crossAxisAlignment:CrossAxisAlignment.start,children:[Text(s['name'] as String,maxLines:1,overflow:TextOverflow.ellipsis,style:const TextStyle(fontWeight:FontWeight.w700,fontSize:14)),const SizedBox(height:2),Text(profileSubtitle(s),maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(fontSize:10,color:secondary,letterSpacing:.5))])),
        const SizedBox(width:5),latency(key,onProbe:(method)=>unawaited(measure((group:g,server:s),method:method))),
        pop([('ping','Проверить пинг'),('pingMethod','Выбрать метод проверки…'),('rename','Переименовать'),('replace','Заменить'),('up','Выше'),('down','Ниже'),if(groups.length>1) ('move','В другую группу'),('delete','Удалить')],(action)=>unawaited(serverAction(g,s,action))),
      ])),
    ));
  }
  Widget groupRow(Json g) {
    final open=g['open']!=false || query.isNotEmpty;
    return Material(color:dark?const Color(0xff20304a):const Color(0xffe5ecf9),borderRadius:BorderRadius.circular(9),child:Row(children:[
      IconButton(tooltip:open?'Свернуть':'Развернуть',onPressed:()=>change(()=>g['open']=g['open']==false),icon:Icon(open?Icons.keyboard_arrow_down:Icons.chevron_right)),
      Expanded(child:Column(crossAxisAlignment:CrossAxisAlignment.start,mainAxisAlignment:MainAxisAlignment.center,children:[
        Text(g['name'] as String,maxLines:1,overflow:TextOverflow.ellipsis,style:const TextStyle(fontSize:14,fontWeight:FontWeight.w800)),
        Text('${servers(g).length} · ${g['routing']==false?'Без правил':'С правилами'}',style:TextStyle(color:secondary,fontSize:11)),
      ])),
      IconButton(tooltip:'Добавить сервер',onPressed:()=>importDialog(group:g),icon:const Icon(Icons.add,size:19)),
      IconButton(tooltip:'Пинг группы',onPressed:()=>groupPing(g),icon:const Icon(Icons.speed,size:19)),
      pop(groupActions(g),(action)=>unawaited(groupAction(g,action))),
    ]));
  }
  List<({Json group,Json? server})> visibleRows() => visibleCache??= [for(final g in groups) ..._rows(g)];
  Iterable<({Json group,Json? server})> _rows(Json g) sync* {
    final groupMatch=query.isEmpty||(g['name'] as String).toLowerCase().contains(query);
    final items=groupMatch?servers(g).cast<Json>():servers(g).cast<Json>().where((s)=>'${s['name']} ${s['host']} ${s['protocol']}'.toLowerCase().contains(query)).toList();
    if(!groupMatch && items.isEmpty) return;
    yield (group:g,server:null);
    if(g['open']!=false || query.isNotEmpty) {for(final s in items) {yield (group:g,server:s);}}
  }
  Widget scanStatus() => ValueListenableBuilder(valueListenable:scan,builder:(context,value,_){
    if(value==null)return const SizedBox.shrink();
    return Padding(padding:const EdgeInsets.only(top:12),child:panel(Padding(padding:const EdgeInsets.fromLTRB(12,4,5,7),child:Column(children:[
      Row(children:[const Icon(Icons.sensors,size:18),const SizedBox(width:8),Expanded(child:Text(value.label,maxLines:1,overflow:TextOverflow.ellipsis,style:const TextStyle(fontWeight:FontWeight.w700))),Text('${value.done}/${value.total}',style:TextStyle(color:secondary)),IconButton(tooltip:'Отменить проверку',onPressed:()=>scanTicket?.cancel(),icon:const Icon(Icons.close,size:17))]),
      LinearProgressIndicator(value:value.total==0?0:value.done/value.total,borderRadius:BorderRadius.circular(3),minHeight:3),
    ]))));
  });
  Widget listHeader() => Column(children:[
    Row(children:[Expanded(child:TextField(controller:search,onChanged:(s)=>setState((){query=s.trim().toLowerCase();visibleCache=null;}),decoration:InputDecoration(isDense:true,filled:true,fillColor:surface,prefixIcon:const Icon(Icons.search,size:20),hintText:'Найти сервер или группу'))),const SizedBox(width:8),
      IconButton.filledTonal(tooltip:'Проверить все группы',onPressed:()=>groupPing(),icon:const Icon(Icons.speed,size:21)),
      const SizedBox(width:5),IconButton.filled(tooltip:'Импортировать профиль',onPressed:()=>importDialog(),icon:const Icon(Icons.add_link_rounded))]),
    scanStatus(),const SizedBox(height:8),
    Row(children:[Expanded(child:caption('ГРУППЫ  /  ${groups.length}')),TextButton.icon(onPressed:addGroup,icon:const Icon(Icons.add,size:17),label:const Text('Новая группа'))]),
  ]);
  Widget emptyList() => panel(Padding(padding:const EdgeInsets.symmetric(vertical:31,horizontal:15),child:Center(child:Column(children:[
    Icon(Icons.layers_outlined,size:31,color:colors.primary),const SizedBox(height:11),Text(groups.isEmpty?'Здесь будут ваши группы':'Ничего не найдено',style:const TextStyle(fontWeight:FontWeight.w800,fontSize:16)),const SizedBox(height:5),Text(groups.isEmpty?'Создайте группу или импортируйте профиль.':'Попробуйте другой запрос.',textAlign:TextAlign.center,style:TextStyle(color:secondary)),
  ]))));
  Widget listBody({Widget? leading}) {
    final entries=visibleRows();
    return CustomScrollView(key:const PageStorageKey('server-list'),slivers:[
      if(leading!=null) SliverToBoxAdapter(child:leading),
      if(entries.isEmpty) SliverToBoxAdapter(child:emptyList()) else SliverFixedExtentList(itemExtent:56,delegate:SliverChildBuilderDelegate((context,i){final r=entries[i];return r.server==null?groupRow(r.group):serverRow(r.group,r.server!);},childCount:entries.length,addAutomaticKeepAlives:false)),
      const SliverToBoxAdapter(child:SizedBox(height:20)),
    ]);
  }
  Widget connectPanel() {
    final s=current;
    final selectedMode=status['mode']??mode;
    final accent=connected?const Color(0xff8ff2d7):const Color(0xffb4c9ff);
    final method=selectedMode=='openvpn'||s?['protocol']=='openvpn'?'OpenVPN':selectedMode=='tun'||widget.mobile?'Xray TUN':'Xray Proxy';
    return DecoratedBox(decoration:const BoxDecoration(borderRadius:BorderRadius.all(Radius.circular(21)),gradient:LinearGradient(begin:Alignment.topLeft,end:Alignment.bottomRight,colors:[Color(0xff243d67),Color(0xff101b30),Color(0xff101e38)])),child:Padding(padding:const EdgeInsets.fromLTRB(18,17,18,18),child:Column(mainAxisSize:MainAxisSize.min,children:[
      Row(children:[const Expanded(child:Text('ПОДКЛЮЧЕНИЕ',maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(color:Color(0xffb5c5df),fontSize:10,fontWeight:FontWeight.w800,letterSpacing:1.2))),tag(connected?'АКТИВНО':'ОТКЛЮЧЕНО',hue:accent,background:Colors.white10)]),
      SizedBox(height:155,child:Stack(alignment:Alignment.center,children:[Positioned.fill(child:OrbitArt(online:connected)),
        Semantics(button:true,label:connected?'Отключиться':'Подключиться',child:Material(color:Colors.transparent,shape:const CircleBorder(),child:InkWell(key:const ValueKey('connection-toggle'),customBorder:const CircleBorder(),onTap:busy?null:toggle,child:Ink(width:86,height:86,decoration:BoxDecoration(shape:BoxShape.circle,gradient:LinearGradient(begin:Alignment.topLeft,end:Alignment.bottomRight,colors:connected?const [Color(0xff46c7aa),Color(0xff146e77)]:const [Color(0xff6689ff),Color(0xff3856cf)]),border:Border.all(color:accent.withValues(alpha:.82))),child:Center(child:busy?const SizedBox.square(dimension:24,child:CircularProgressIndicator(strokeWidth:2.5,color:Colors.white)):const Icon(Icons.power_settings_new_rounded,color:Colors.white,size:36))))),),
      ])),
      Text(connected?'Отключиться':'Подключиться',style:const TextStyle(color:Colors.white,fontSize:23,fontWeight:FontWeight.w800,letterSpacing:-.45)),const SizedBox(height:4),
      if(connected) OrbitClock(since:status['since'] as int? ?? DateTime.now().millisecondsSinceEpoch) else Text(autoSelect?'Автовыбор по всем группам':method,style:const TextStyle(color:Color(0xffbacbe8),fontSize:12)),
      const SizedBox(height:18),
      DecoratedBox(decoration:BoxDecoration(color:Colors.white.withValues(alpha:.07),borderRadius:BorderRadius.circular(12),border:Border.all(color:Colors.white10)),child:Padding(padding:const EdgeInsets.fromLTRB(11,6,4,6),child:Row(children:[Icon(Icons.language,color:accent,size:19),const SizedBox(width:9),Expanded(child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[Text(s?['name'] as String? ?? 'Сервер не выбран',maxLines:1,overflow:TextOverflow.ellipsis,style:const TextStyle(color:Colors.white,fontWeight:FontWeight.w700,fontSize:13)),Text(s==null?'Импортируйте профиль':method,style:const TextStyle(color:Color(0xffafc1de),fontSize:10))])),IconButton(tooltip:'Проверить пинг',onPressed:s==null?null:(){final g=groupFor(s['id'] as String);if(g!=null) measure((group:g,server:s));},color:accent,icon:const Icon(Icons.speed,size:20))]))),
      if((status['message'] as String? ?? '').isNotEmpty) Padding(padding:const EdgeInsets.only(top:8),child:Text(status['message'] as String,style:const TextStyle(color:Color(0xffffbaba)))),
    ])));
  }
  Widget serversPage() => LayoutBuilder(builder:(context,box){
    final desktop=box.maxWidth>=760 && !widget.mobile;
    final h=heading('Серверы','Профили, группы и состояние сети.');
    return Padding(padding:EdgeInsets.fromLTRB(desktop?28:16,desktop?23:13,desktop?28:16,0),child:desktop?
      Column(crossAxisAlignment:CrossAxisAlignment.start,children:[h,const SizedBox(height:16),Expanded(child:Row(crossAxisAlignment:CrossAxisAlignment.start,children:[
        Expanded(flex:6,child:Column(children:[listHeader(),Expanded(child:listBody())])),const SizedBox(width:20),Expanded(flex:4,child:SingleChildScrollView(child:Column(children:[connectPanel(),const SizedBox(height:10),panel(SwitchListTile(title:const Text('Автовыбор сервера',style:TextStyle(fontSize:13,fontWeight:FontWeight.w700)),subtitle:const Text('Повторные замеры по всем группам',style:TextStyle(fontSize:11)),value:autoSelect,onChanged:busy?null:(s)=>change(()=>autoSelect=s,structural:false)))]))),
      ]))]):listBody(leading:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[h,const SizedBox(height:12),connectPanel(),const SizedBox(height:10),listHeader()])));
  });
  Widget choice(String label,String subtitle,String value,Map<String,String> options,ValueChanged<String> onChanged) => ListTile(
    title:Text(label),subtitle:Text(subtitle),trailing:DropdownButton<String>(value:value,items:[for(final e in options.entries) DropdownMenuItem(value:e.key,child:Text(e.value))],onChanged:(s){if(s!=null) onChanged(s);}),
  );
  Future<void> addQuickTile() async {
    try {
      final result=await engine!.call('addTile');
      if (!mounted) return;
      if (result=='added' || result=='exists') {
        notice(result=='added'?'Плитка Orbit VPN добавлена.':'Плитка Orbit VPN уже добавлена.');
      } else if (result!='cancelled') {
        await showDialog<void>(context:context,builder:(ctx)=>AlertDialog(
          title:const Text('Плитка Orbit VPN'),
          content:const Text('Полностью откройте шторку Android, нажмите «Изменить» (карандаш) и перетащите Orbit VPN в активные плитки.'),
          actions:[TextButton(onPressed:()=>Navigator.pop(ctx),child:const Text('Понятно'))],
        ));
      }
    } catch(e) {notice(clean(e));}
  }
  Widget settingsPage() => SingleChildScrollView(padding:const EdgeInsets.all(24),child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[
    heading('Настройки','Интерфейс, подключение, подписки и способы проверки.'),const SizedBox(height:21),
    caption('ИНТЕРФЕЙС'),const SizedBox(height:8),
    panel(choice('Тема','Цветовая схема интерфейса',theme,{'system':'Системная','light':'Светлая','dark':'Тёмная'},(s){change(()=>theme=s);widget.theme(s);})),const SizedBox(height:19),
    caption('ПОДКЛЮЧЕНИЕ'),const SizedBox(height:8),
    panel(Column(children:[choice('Режим',widget.mobile?'Android использует системный VpnService.':'Авто выбирает Proxy или OpenVPN. TUN и OpenVPN требуют прав администратора.',mode,{'auto':'Авто',if(!widget.mobile)'proxy':'Proxy','tun':'TUN · Xray',if(!widget.mobile)'openvpn':'OpenVPN'},(s)=>change(()=>mode=s)),const Divider(height:1),
      SwitchListTile(title:const Text('Автовыбор сервера'),subtitle:const Text('Три замера по всем группам. Сравнивает число ответов, задержку и разброс.'),value:autoSelect,onChanged:(s)=>change(()=>autoSelect=s)),const Divider(height:1),
      SwitchListTile(title:const Text('Подключаться при запуске'),subtitle:const Text('Только после установки или поставки Xray.'),value:autoConnect,onChanged:(s)=>change(()=>autoConnect=s)),const Divider(height:1),
      if(widget.mobile)...[ListTile(leading:const Icon(Icons.dashboard_customize_outlined),title:const Text('Добавить плитку в шторку'),subtitle:const Text('Быстрое подключение к последнему выбранному серверу'),trailing:const Icon(Icons.add),onTap:addQuickTile),const Divider(height:1)],
      const ListTile(leading:Icon(Icons.info_outline),title:Text('Прокси для отдельных приложений'),subtitle:Text('В этой сборке недоступны. Системный Proxy не охватывает программы, которые его игнорируют.')),
    ])),const SizedBox(height:19),
    caption('ПИНГ И ПОДПИСКИ'),const SizedBox(height:8),
    panel(Column(children:[choice('Метод проверки','Авто: HTTPS HEAD через узел Xray. TCP проверяет порт, ICMP — эхо-ответ от адреса.',pingMode,{'auto':'Авто','tcp':'TCP','get':'HTTPS GET','head':'HTTPS HEAD','icmp':'ICMP'},(s)=>change(()=>pingMode=s)),const Divider(height:1),
      ListTile(title:const Text('Тестовый HTTPS URL'),subtitle:Text(testUrl,maxLines:1,overflow:TextOverflow.ellipsis),trailing:const Icon(Icons.chevron_right),onTap:() async {final s=await prompt('Тестовый URL','https://…',initial:testUrl); if(s!=null && s.isNotEmpty) change(()=>testUrl=s);}),const Divider(height:1),
      ListTile(title:const Text('User-Agent подписок'),subtitle:Text(ua.isEmpty?'OrbitVPN/0.1':ua,maxLines:1,overflow:TextOverflow.ellipsis),trailing:const Icon(Icons.chevron_right),onTap:() async {final s=await prompt('User-Agent подписок','Пусто — значение по умолчанию',initial:ua); if(s!=null) change(()=>ua=s);}),
    ])),
  ]));
  Widget aboutPage() => SingleChildScrollView(padding:const EdgeInsets.all(24),child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[
    heading('О программе','Orbit VPN · 0.2'),const SizedBox(height:20),
    panel(const Column(children:[ListTile(leading:Icon(Icons.security),title:Text('Профили хранятся локально'),subtitle:Text('Не пересылайте свой файл настроек: он может содержать ключи доступа.')),Divider(height:1),ListTile(leading:Icon(Icons.router_outlined),title:Text('Серверы не включены'),subtitle:Text('Добавьте собственный сервер или открытую подписку. Закрытые happ:// подписки не поддерживаются.')),Divider(height:1),ListTile(leading:Icon(Icons.settings_ethernet),title:Text('Режимы соединения зависят от платформы'),subtitle:Text('Proxy не охватывает программы, игнорирующие системный прокси.'))])),
  ]));
  @override
  Widget build(BuildContext context) => LayoutBuilder(builder:(context,space){
    final wide=space.maxWidth>=740 && !widget.mobile && space.maxHeight>=360;
    final body=loading?const Center(child:CircularProgressIndicator()):startupError!=null?Center(child:Padding(padding:const EdgeInsets.all(24),child:Text(startupError!,textAlign:TextAlign.center))):switch(page){'settings'=>settingsPage(),'about'=>aboutPage(),_=>serversPage()};
    return Scaffold(body:SafeArea(child:Row(children:[if(wide)sidebar(),Expanded(child:body)])),bottomNavigationBar:wide?null:NavigationBar(selectedIndex:['servers','settings','about'].indexOf(page),onDestinationSelected:(i)=>setState(()=>page=['servers','settings','about'][i]),destinations:const [NavigationDestination(icon:Icon(Icons.dns_outlined),label:'Серверы'),NavigationDestination(icon:Icon(Icons.settings_outlined),label:'Настройки'),NavigationDestination(icon:Icon(Icons.info_outline),label:'О программе')]));
  });
}
class _Logo extends StatelessWidget {
  const _Logo();
  @override
  Widget build(BuildContext context)=>Container(width:39,height:39,decoration:BoxDecoration(borderRadius:BorderRadius.circular(12),gradient:const LinearGradient(colors:[Color(0xff7e71ef),Color(0xff4f46c5)],begin:Alignment.topLeft,end:Alignment.bottomRight)),child:const Icon(Icons.blur_circular_rounded,color:Colors.white,size:25));
}
class _SideItem extends StatelessWidget {
  const _SideItem({required this.icon,required this.label,required this.active,required this.onTap});
  final IconData icon; final String label; final bool active; final VoidCallback onTap;
  @override
  Widget build(BuildContext context){return ListTile(dense:true,horizontalTitleGap:10,shape:RoundedRectangleBorder(borderRadius:BorderRadius.circular(11)),selected:active,selectedTileColor:const Color(0xff2a3e62),leading:Icon(icon,size:20,color:active?const Color(0xffc4d6ff):const Color(0xff8fa7c9)),title:Text(label,style:TextStyle(color:active?Colors.white:const Color(0xffaabbd6),fontWeight:active?FontWeight.w800:FontWeight.w600)),onTap:onTap);}
}

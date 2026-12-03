import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:ui' show AppExitResponse;

import 'package:file_selector/file_selector.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'bridge.dart';
import 'qr.dart';

void main() => runApp(const OrbitApp());

const brand = Color(0xff6356de);
const ink = Color(0xff192138);
const muted = Color(0xff67718b);

class OrbitApp extends StatefulWidget {
  const OrbitApp({super.key, this.engine});
  final Engine? engine;
  @override
  State<OrbitApp> createState() => _OrbitAppState();
}

class _OrbitAppState extends State<OrbitApp> {
  ThemeMode mode = ThemeMode.system;
  ThemeData theme(Brightness b) => ThemeData(
    fontFamily: Platform.isWindows ? 'Segoe UI' : null,
    colorScheme: ColorScheme.fromSeed(seedColor: brand, brightness: b),
    scaffoldBackgroundColor: b == Brightness.light ? const Color(0xfff6f7fc) : const Color(0xff151827),
    useMaterial3: true,
    inputDecorationTheme: const InputDecorationTheme(border: OutlineInputBorder(borderRadius: BorderRadius.all(Radius.circular(13)))),
  );
  @override
  Widget build(BuildContext context) => MaterialApp(
    debugShowCheckedModeBanner: false,
    title: 'Orbit VPN', theme: theme(Brightness.light), darkTheme: theme(Brightness.dark), themeMode: mode,
    home: Dashboard(engine: widget.engine, theme: (s) => setState(() => mode = ThemeMode.values.byName(s))),
  );
}

class Dashboard extends StatefulWidget {
  const Dashboard({super.key, this.engine, required this.theme});
  final Engine? engine;
  final ValueChanged<String> theme;
  @override
  State<Dashboard> createState() => _DashboardState();
}

class _DashboardState extends State<Dashboard> with WidgetsBindingObserver {
  Engine? engine;
  Timer? poll;
  Future<void> writes = Future.value();
  final List<Json> groups = [];
  final Map<String, int?> delays = {};
  final Set<String> checking = {};
  final search = TextEditingController();
  String selected = '', page = 'servers', query = '', theme = 'system', mode = 'auto', ua = '', pingMode = 'tcp';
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
  Color get surface => dark ? const Color(0xff202437) : Colors.white;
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
    poll?.cancel(); search.dispose(); WidgetsBinding.instance.removeObserver(this); super.dispose();
  }
  @override
  Future<AppExitResponse> didRequestAppExit() async {
    if (exiting) return AppExitResponse.exit;
    exiting = true;
    await writes;
    try { await engine?.close(); } catch (_) { /* The bridge also observes EOF on its parent pipe. */ }
    return AppExitResponse.exit;
  }

  Future<void> boot() async {
    try {
      engine = widget.engine ?? await Bridge.start();
      final data = await engine!.call('load') as Json?;
      status = await engine!.call('status') as Json;
      if (!mounted) return;
      if (data != null) {
        groups.addAll((data['groups'] as List<dynamic>).cast<Json>());
        selected = data['selected'] as String? ?? '';
        theme = data['theme'] as String? ?? 'system'; mode = data['mode'] as String? ?? 'auto';
        ua = data['ua'] as String? ?? ''; pingMode = data['pingMode'] as String? ?? 'tcp';
        testUrl = data['testUrl'] as String? ?? testUrl;
        autoSelect = data['autoSelect'] == true; autoConnect = data['autoConnect'] == true;
        widget.theme(theme);
      }
      poll = Timer.periodic(const Duration(seconds: 1), (_) async {
        if (!mounted || busy || exiting) return;
        try { final s = await engine!.call('status') as Json; if (mounted && !busy) setState(() => status = s); } catch (_) { /* Do not interrupt editing on an isolated polling error. */ }
      });
    } catch (e) { startupError = clean(e); }
    if (!mounted) return;
    setState(() => loading = false);
    if (startupError == null && autoConnect && (current != null || (autoSelect && all.isNotEmpty)) && (status['installed'] == true || current?['protocol'] == 'openvpn')) {
      unawaited(toggle());
    }
  }

  String clean(Object e) => e.toString().replaceFirst(RegExp(r'^(Bad state|FormatException|TimeoutException):\s*'), '');
  void notice(String text) { if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text))); }
  void change(VoidCallback action) {
    if (!mounted) return;
    setState(action);
    if (engine == null || startupError != null) return;
    final state = jsonDecode(jsonEncode({'groups': groups, 'selected': selected, 'theme': theme, 'mode': mode, 'autoSelect': autoSelect, 'autoConnect': autoConnect, 'ua': ua, 'pingMode': pingMode, 'testUrl': testUrl})) as Json;
    writes = writes.then((_) async { try { await engine!.call('save', state); } catch (e) { notice(clean(e)); } });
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

  Future<void> importDialog({Json? group, Json? replace}) async {
    if (engine == null || startupError != null) return;
    final type = await showDialog<String>(context: context, builder: (ctx) => SimpleDialog(title: Text(replace == null ? 'Добавить серверы' : 'Заменить профиль'), children: [
      for (final (kind,icon,label) in [('text',Icons.content_paste,'Вставить ссылку, TXT или JSON'),('file',Icons.description_outlined,'Открыть файл JSON / TXT / OVPN'),('qr',Icons.qr_code_2,'Открыть изображение QR'),('url',Icons.link,'Открытая HTTPS-подписка')])
        SimpleDialogOption(onPressed: () => Navigator.pop(ctx,kind), child: ListTile(leading: Icon(icon), title: Text(label), contentPadding: EdgeInsets.zero)),
    ]));
    if (!mounted || type == null) return;
    try {
      String? text;
      var ovpn=false;
      if (type == 'file' || type == 'qr') {
        final file = await openFile(acceptedTypeGroups: [XTypeGroup(label: type=='file'?'Профили Xray и OpenVPN':'Изображения', extensions: type=='file'?['json','txt','ovpn']:['png','jpg','jpeg','bmp'])]);
        if (file == null) return;
        if (await file.length() > (type == 'qr' ? 10*1024*1024 : 2*1024*1024)) throw const FormatException('Файл слишком большой.');
        ovpn=file.name.toLowerCase().endsWith('.ovpn');
        final bytes = await file.readAsBytes();
        text = type=='qr' ? await compute(decodeQr,bytes) : utf8.decode(bytes);
      } else if (type=='url') { text = await prompt('Подписка', 'https://…'); }
      else { final clip = (await Clipboard.getData(Clipboard.kTextPlain))?.text ?? ''; if (!mounted) return; text=await prompt('Импорт профиля', 'Ссылка, TXT или JSON', initial: clip.length < 100000 ? clip : '', lines: 5); }
      if (!mounted || text == null || text.trim().isEmpty) return;
      final isUrl = type=='url' || (text.startsWith('https://') && !text.contains(RegExp(r'\s')));
      final result = await engine!.call('import', {'text':text,'subscription':isUrl,'openvpn':ovpn,'userAgent':(group?['ua'] as String?)?.isNotEmpty == true ? group!['ua'] : ua}) as Json;
      final profiles = (result['profiles'] as List<dynamic>).cast<Json>();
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
        if (replace != null) { final key=replace['id'] as String; replace..clear()..addAll(profiles.single)..['id']=key; delays.remove(key); }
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
      notice('Импортировано: ${profiles.length}${result['skipped']==0 ? '' : ' · пропущено: ${result['skipped']}'}');
    } catch (e) { notice(clean(e)); }
  }

  Future<int?> measure(Json s, {bool quiet=false, bool forceTcp=false}) async {
    final key=s['id'] as String;
    if (!mounted || checking.contains(key)) return null;
    setState(() => checking.add(key));
    try {
      final method = forceTcp ? 'tcp' : (s['protocol']=='openvpn' && (pingMode=='get' || pingMode=='head') ? 'icmp' : pingMode);
      final result=await engine!.call('ping',{'host':s['host'],'port':s['port'],'method':method,'url':testUrl,'config':s['config'],'routing':groupFor(key)?['routing'] != false}) as Json;
      if (mounted) setState(() => delays[key]=result['ms'] as int?);
      return result['ms'] as int?;
    } catch (e) { if (!quiet) notice(clean(e)); return null; }
    finally { if (mounted) setState(() => checking.remove(key)); }
  }
  Future<void> groupPing(Json g) async {
    final list = servers(g).cast<Json>().toList();
    if (list.isEmpty) { notice('В группе пока нет серверов.'); return; }
    var next=0, ok=0;
    await Future.wait(List.generate(4, (_) async { while (mounted && next<list.length) { if (await measure(list[next++],quiet:true)!=null) ok++; } }));
    notice('Проверено: ${list.length} · ответили: $ok');
  }

  Future<void> toggle() async {
    if (busy || engine == null || startupError != null) return;
    if (!connected && current == null && (!autoSelect || all.isEmpty)) { notice('Сначала импортируйте и выберите сервер.'); return; }
    setState(() => busy = true);
    try {
      if (connected) { final s=await engine!.call('disconnect') as Json; if (mounted) setState(() => status=s); return; }
      if (status['installed'] != true && current?['protocol'] != 'openvpn') {
        if (!await confirm('Установить Xray?', 'Orbit скачает закреплённую версию Xray из официального репозитория и проверит контрольную сумму.')) return;
        final s=await engine!.call('install') as Json; if (!mounted) return; setState(() => status=s);
      }
      var server=current;
      if (autoSelect) {
        final candidates=(groupFor(selected)==null ? all : servers(groupFor(selected)!).cast<Json>()).take(16).toList();
        var index=0; int? best;
        await Future.wait(List.generate(4, (_) async { while (mounted && index<candidates.length) { final candidate=candidates[index++]; final result=await measure(candidate,quiet:true,forceTcp:true); if (result!=null && (best==null || result<best!)) { best=result; server=candidate; } } }));
        if (best==null) throw StateError('Автовыбор: ни один проверенный сервер не ответил по TCP. Выберите сервер вручную.');
      }
      if (server == null || !mounted) return;
      final target = server!;
      final key=target['id'] as String;
      final result=await engine!.call('connect',{'id':key,'config':target['config'],'routing':groupFor(key)?['routing'] != false,'mode':mode}) as Json;
      if (mounted) change(() { selected=key; status=result['status'] as Json; });
    } catch (e) { notice(clean(e)); }
    finally { if (mounted) setState(() => busy=false); }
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

  Future<void> serverAction(Json g,Json s,String action) async {
    final list=servers(g); final idx=list.indexOf(s);
    final locked=status['active']==s['id'];
    switch (action) {
      case 'ping': await measure(s);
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

  Widget spaced(Widget w) => Padding(padding: const EdgeInsets.only(bottom: 14), child:w);
  Widget menuItem(String key,IconData icon,String title) => _SideItem(icon:icon,label:title,active:page==key,onTap:()=>setState(()=>page=key));
  Widget caption(String text) => Text(text,style:TextStyle(color:secondary,fontSize:12,fontWeight:FontWeight.w700,letterSpacing:1.2));
  Widget heading(String title,String subtitle) => Column(crossAxisAlignment:CrossAxisAlignment.start,children:[
    Text(title,style:TextStyle(fontSize:32,fontWeight:FontWeight.w800,letterSpacing:-1.1,color:colors.onSurface)),
    const SizedBox(height:4),Text(subtitle,style:TextStyle(fontSize:14,color:secondary)),
  ]);
  Widget sidebar() => Container(width:205, decoration:BoxDecoration(color:surface,border:Border(right:BorderSide(color:colors.outlineVariant.withValues(alpha:.55)))),padding:const EdgeInsets.fromLTRB(15,24,15,18),child:Column(children:[
    Padding(padding:const EdgeInsets.only(left:7,bottom:36),child:Row(children:[const _Logo(), const SizedBox(width:10),Expanded(child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[Text('Orbit VPN',maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(fontSize:19,fontWeight:FontWeight.w800,color:colors.onSurface)),Text('Сетевой клиент',maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(color:secondary,fontSize:11))]))])),
    Align(alignment:Alignment.centerLeft,child:Padding(padding:const EdgeInsets.only(left:12,bottom:10),child:caption('ПРОСТРАНСТВО'))),
    menuItem('servers',Icons.dns_outlined,'Серверы'),
    menuItem('settings',Icons.settings_outlined,'Настройки'),
    menuItem('about',Icons.info_outline,'О программе'),
    const Spacer(),
    const Divider(height:20),
    Row(children:[const SizedBox(width:10),Icon(Icons.desktop_windows_outlined,size:16,color:secondary),const SizedBox(width:9),Expanded(child:Text('Windows · 0.1',maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(color:secondary,fontSize:12)))]),
  ]));
  Widget panel(Widget child,{EdgeInsetsGeometry? padding}) => Container(decoration:BoxDecoration(color:surface,borderRadius:BorderRadius.circular(19),border:Border.all(color:colors.outlineVariant.withValues(alpha:.6))),padding:padding,child:child);
  List<(String, String)> groupActions(Json g) => [('add','Добавить серверы'), if(g['subscription']!=null) ...[('refresh','Обновить подписку'),('copy','Копировать URL')],('rename','Переименовать'),('agent','User-Agent группы'),('routing',g['routing']==false?'Включить маршрутизацию':'Выключить маршрутизацию'),('up','Переместить выше'),('down','Переместить ниже'),('clear','Очистить группу'),('delete','Удалить группу')];
  Widget pop(List<(String,String)> commands,ValueChanged<String> action) => PopupMenuButton<String>(tooltip:'Действия',onSelected:action,itemBuilder:(_)=>[for(final (id,title) in commands) PopupMenuItem(value:id,child:Text(title))]);
  Widget tag(String text,{Color? hue}) { final c=hue??colors.primary;return Container(padding:const EdgeInsets.symmetric(horizontal:9,vertical:4),decoration:BoxDecoration(color:c.withValues(alpha:.1),borderRadius:BorderRadius.circular(20)),child:Text(text,style:TextStyle(color:c,fontSize:11,fontWeight:FontWeight.w700))); }
  Widget serverRow(Json g,Json s) {
    final key=s['id'] as String;
    final active=key==selected;
    return Material(color:active?colors.primary.withValues(alpha:.085):Colors.transparent,child:InkWell(
      onTap:()=>change(()=>selected=key),
      child:Padding(padding:const EdgeInsets.fromLTRB(14,6,5,6),child:Row(children:[
        Container(width:33,height:33,decoration:BoxDecoration(color:colors.primary.withValues(alpha:.09),borderRadius:BorderRadius.circular(9)),child:Icon(Icons.language_rounded,size:18,color:colors.primary)),const SizedBox(width:10),
        Expanded(child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[Text(s['name'] as String,maxLines:1,overflow:TextOverflow.ellipsis,style:const TextStyle(fontWeight:FontWeight.w700)),
          Text('${s['protocol']} / ${s['network']} / ${s['security']}'.toUpperCase(),maxLines:1,overflow:TextOverflow.ellipsis,style:TextStyle(fontSize:10.5,color:secondary,letterSpacing:.45))])),
        if (checking.contains(key)) const SizedBox(width:15,height:15,child:CircularProgressIndicator(strokeWidth:2))
        else if(delays.containsKey(key)) tag(delays[key]==null?'Нет ответа':'${delays[key]} мс',hue:dark?null:const Color(0xff127863)),
        pop([('ping','Проверить пинг'),('rename','Переименовать'),('replace','Заменить'),('up','Выше'),('down','Ниже'),if(groups.length>1) ('move','В другую группу'),('delete','Удалить')],(action)=>unawaited(serverAction(g,s,action))),
      ])),
    ));
  }
  Widget groupTile(Json g) {
    final found=servers(g).cast<Json>().where((s)=>'${s['name']} ${s['host']} ${s['protocol']}'.toLowerCase().contains(query)).toList();
    final expanded=g['open']!=false || query.isNotEmpty;
    return panel(ClipRRect(borderRadius:BorderRadius.circular(18),child:Column(children:[
      ListTile(horizontalTitleGap:9,contentPadding:const EdgeInsets.only(left:4,right:4),
        leading:IconButton(tooltip:expanded?'Свернуть':'Развернуть',icon:Icon(expanded?Icons.keyboard_arrow_down:Icons.chevron_right),onPressed:()=>change(()=>g['open']=!expanded)),
        title:Text(g['name'] as String,maxLines:1,overflow:TextOverflow.ellipsis,style:const TextStyle(fontWeight:FontWeight.w800)),
        subtitle:Text('${servers(g).length} · ${g['routing']==false?'Без правил':'С правилами'}',style:TextStyle(color:secondary,fontSize:11)),
        trailing:Row(mainAxisSize:MainAxisSize.min,children:[IconButton(tooltip:'Добавить сервер',onPressed:()=>importDialog(group:g),icon:const Icon(Icons.add,size:19)),IconButton(tooltip:'Пинг группы',onPressed:() => groupPing(g),icon:const Icon(Icons.speed,size:19)),pop(groupActions(g),(action)=>unawaited(groupAction(g,action)))])),
      if(expanded) ...[const Divider(height:1),if(found.isEmpty) Padding(padding:const EdgeInsets.all(17),child:Text(query.isEmpty?'Добавьте первый сервер':'Серверы не найдены',style:TextStyle(color:secondary))),
        if (found.isNotEmpty) ConstrainedBox(constraints:const BoxConstraints(maxHeight:420),child:ListView.separated(shrinkWrap:true,primary:false,physics:const ClampingScrollPhysics(),itemCount:found.length,separatorBuilder:(_,__)=>const Divider(height:1),itemBuilder:(_,i)=>serverRow(g,found[i]))),
      ],
    ])));
  }
  Widget listPanel() => Column(crossAxisAlignment:CrossAxisAlignment.start,children:[
    Row(children:[Expanded(child:TextField(controller:search,onChanged:(s)=>setState(()=>query=s.trim().toLowerCase()),decoration:InputDecoration(isDense:true,filled:true,fillColor:surface,prefixIcon:const Icon(Icons.search,size:21),hintText:'Найти сервер или группу'))),const SizedBox(width:9),Tooltip(message:'Импортировать профиль',child:FilledButton.tonal(onPressed:()=>importDialog(),style:FilledButton.styleFrom(minimumSize:const Size(50,49),padding:EdgeInsets.zero),child:const Icon(Icons.file_upload_outlined)))]),
    const SizedBox(height:19),
    Row(mainAxisAlignment:MainAxisAlignment.spaceBetween,children:[caption('ГРУППЫ · ${groups.length}'),TextButton.icon(onPressed:addGroup,icon:const Icon(Icons.add,size:17),label:const Text('Новая группа'))]),
    const SizedBox(height:4),
    if(groups.isEmpty) panel(Padding(padding:const EdgeInsets.symmetric(vertical:35,horizontal:18),child:Center(child:Column(children:[
      Icon(Icons.layers_outlined,size:34,color:colors.primary),const SizedBox(height:13),const Text('Здесь будут ваши группы',style:TextStyle(fontWeight:FontWeight.w800,fontSize:16)),const SizedBox(height:6),Text('Создайте группу или импортируйте профиль.',textAlign:TextAlign.center,style:TextStyle(color:secondary)),const SizedBox(height:13),OutlinedButton.icon(onPressed:addGroup,icon:const Icon(Icons.create_new_folder_outlined),label:const Text('Создать группу')),
    ])))),
    for (final g in groups.where((g)=>query.isEmpty || (g['name'] as String).toLowerCase().contains(query) || servers(g).any((s)=>'${s['name']} ${s['host']} ${s['protocol']}'.toLowerCase().contains(query)))) spaced(groupTile(g)),
  ]);
  String duration() {
    final ms=status['since'] as int? ?? 0;
    final secs=(DateTime.now().millisecondsSinceEpoch-ms)~/1000;
    if (!connected || secs<0) return '00:00:00';
    return [secs~/3600,secs~/60%60,secs%60].map((x)=>x.toString().padLeft(2,'0')).join(':');
  }
  Widget connectPanel() {
    final s=current;
    final activeColor=connected?const Color(0xff13836e):colors.primary;
    return panel(Padding(padding:const EdgeInsets.fromLTRB(20,17,20,21),child:Column(children:[
      Row(mainAxisAlignment:MainAxisAlignment.spaceBetween,children:[caption('ПОДКЛЮЧЕНИЕ'),tag(connected?(status['mode']=='tun'?'TUN активен':status['mode']=='openvpn'?'OpenVPN активен':'Прокси активен'):'Отключено',hue:activeColor)]),
      const SizedBox(height:24),
      Semantics(button:true,label:connected?'Отключиться':'Подключиться',child:Tooltip(message:connected?'Отключиться':'Подключиться',child:InkResponse(onTap:busy?null:toggle,radius:95,child:Container(width:166,height:166,padding:const EdgeInsets.all(12),decoration:BoxDecoration(shape:BoxShape.circle,border:Border.all(color:activeColor.withValues(alpha:.22)),color:activeColor.withValues(alpha:.035)),child:Container(padding:const EdgeInsets.all(11),decoration:BoxDecoration(shape:BoxShape.circle,color:activeColor.withValues(alpha:.09)),child:Container(decoration:BoxDecoration(shape:BoxShape.circle,gradient:LinearGradient(colors:[activeColor,Color.lerp(activeColor,const Color(0xff2d255b),.27)!],begin:Alignment.topLeft,end:Alignment.bottomRight),boxShadow:[BoxShadow(color:activeColor.withValues(alpha:.24),blurRadius:26,offset:const Offset(0,10))]),child:Center(child:busy?const SizedBox(width:31,height:31,child:CircularProgressIndicator(strokeWidth:3,color:Colors.white)):const Icon(Icons.power_settings_new_rounded,size:43,color:Colors.white)))))))),
      const SizedBox(height:14),Text(connected?'Отключиться':'Подключиться',style:const TextStyle(fontSize:20,fontWeight:FontWeight.w800)),
      const SizedBox(height:4),Text(connected?duration():s==null?'Сначала добавьте профиль':(s['protocol']=='openvpn'?'Туннель OpenVPN':mode=='tun'?'Туннель TUN · Xray':'Системный прокси · Xray'),style:TextStyle(color:secondary,fontSize:12)),
      const SizedBox(height:19),const Divider(),const SizedBox(height:8),
      Row(children:[Icon(Icons.public,color:colors.primary),const SizedBox(width:10),Expanded(child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[Text(s?['name'] as String? ?? 'Сервер не выбран',maxLines:1,overflow:TextOverflow.ellipsis,style:const TextStyle(fontWeight:FontWeight.w700)),Text(connected?'Проверьте доступность через пинг':s==null?'Выберите сервер в списке':'Выбранный профиль',style:TextStyle(color:secondary,fontSize:11))])),IconButton(tooltip:'Проверить пинг',onPressed:s==null?null:()=>measure(s),icon:const Icon(Icons.speed))]),
      if ((status['message'] as String? ?? '').isNotEmpty) Padding(padding:const EdgeInsets.only(top:10),child:Text(status['message'] as String,style:TextStyle(color:colors.error))),
    ])));
  }
  Widget serversPage() => LayoutBuilder(builder:(context,box)=>SingleChildScrollView(padding:EdgeInsets.all(box.maxWidth<620?16:28),child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[
    heading('Серверы','Управляйте профилями, группами и подключением.'),const SizedBox(height:22),
    if(box.maxWidth>=770) Row(crossAxisAlignment:CrossAxisAlignment.start,children:[Expanded(flex:6,child:listPanel()),const SizedBox(width:19),Expanded(flex:4,child:connectPanel())])
    else Column(children:[connectPanel(),const SizedBox(height:20),listPanel()]),
  ])));
  Widget choice(String label,String subtitle,String value,Map<String,String> options,ValueChanged<String> onChanged) => ListTile(
    title:Text(label),subtitle:Text(subtitle),trailing:DropdownButton<String>(value:value,items:[for(final e in options.entries) DropdownMenuItem(value:e.key,child:Text(e.value))],onChanged:(s){if(s!=null) onChanged(s);}),
  );
  Widget settingsPage() => SingleChildScrollView(padding:const EdgeInsets.all(24),child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[
    heading('Настройки','Интерфейс, подключение, подписки и способы проверки.'),const SizedBox(height:21),
    caption('ИНТЕРФЕЙС'),const SizedBox(height:8),
    panel(choice('Тема','Цветовая схема интерфейса',theme,{'system':'Системная','light':'Светлая','dark':'Тёмная'},(s){change(()=>theme=s);widget.theme(s);})),const SizedBox(height:19),
    caption('ПОДКЛЮЧЕНИЕ'),const SizedBox(height:8),
    panel(Column(children:[choice('Режим','Авто выбирает Proxy или OpenVPN по профилю. TUN и OpenVPN требуют права администратора.',mode,{'auto':'Авто','proxy':'Proxy','tun':'TUN · Xray','openvpn':'OpenVPN'},(s)=>change(()=>mode=s)),const Divider(height:1),
      SwitchListTile(title:const Text('Автовыбор сервера'),subtitle:const Text('Проверяет по TCP до 16 профилей выбранной группы.'),value:autoSelect,onChanged:(s)=>change(()=>autoSelect=s)),const Divider(height:1),
      SwitchListTile(title:const Text('Подключаться при запуске'),subtitle:const Text('Только после установки или поставки Xray.'),value:autoConnect,onChanged:(s)=>change(()=>autoConnect=s)),const Divider(height:1),
      const ListTile(leading:Icon(Icons.info_outline),title:Text('Прокси для отдельных приложений'),subtitle:Text('В этой сборке недоступны. Системный Proxy не охватывает программы, которые его игнорируют.')),
    ])),const SizedBox(height:19),
    caption('ПИНГ И ПОДПИСКИ'),const SizedBox(height:8),
    panel(Column(children:[choice('Метод проверки','TCP проверяет порт; GET и HEAD проверяют через Xray.',pingMode,{'tcp':'TCP','get':'Proxy GET','head':'Proxy HEAD','icmp':'ICMP'},(s)=>change(()=>pingMode=s)),const Divider(height:1),
      ListTile(title:const Text('Тестовый HTTPS URL'),subtitle:Text(testUrl,maxLines:1,overflow:TextOverflow.ellipsis),trailing:const Icon(Icons.chevron_right),onTap:() async {final s=await prompt('Тестовый URL','https://…',initial:testUrl); if(s!=null && s.isNotEmpty) change(()=>testUrl=s);}),const Divider(height:1),
      ListTile(title:const Text('User-Agent подписок'),subtitle:Text(ua.isEmpty?'OrbitVPN/0.1':ua,maxLines:1,overflow:TextOverflow.ellipsis),trailing:const Icon(Icons.chevron_right),onTap:() async {final s=await prompt('User-Agent подписок','Пусто — значение по умолчанию',initial:ua); if(s!=null) change(()=>ua=s);}),
    ])),
  ]));
  Widget aboutPage() => SingleChildScrollView(padding:const EdgeInsets.all(24),child:Column(crossAxisAlignment:CrossAxisAlignment.start,children:[
    heading('О программе','Orbit VPN · 0.1'),const SizedBox(height:20),
    panel(const Column(children:[ListTile(leading:Icon(Icons.security),title:Text('Профили хранятся локально'),subtitle:Text('Не пересылайте свой файл настроек: он может содержать ключи доступа.')),Divider(height:1),ListTile(leading:Icon(Icons.router_outlined),title:Text('Серверы не включены'),subtitle:Text('Добавьте собственный сервер или открытую подписку. Закрытые happ:// подписки не поддерживаются.')),Divider(height:1),ListTile(leading:Icon(Icons.settings_ethernet),title:Text('Windows: Proxy и экспериментальный TUN'),subtitle:Text('Proxy не охватывает программы, игнорирующие системный прокси.'))])),
  ]));
  @override
  Widget build(BuildContext context) => LayoutBuilder(builder:(context,space){
    final wide=space.maxWidth>=740;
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
  Widget build(BuildContext context){final cs=Theme.of(context).colorScheme;return ListTile(dense:true,horizontalTitleGap:10,shape:RoundedRectangleBorder(borderRadius:BorderRadius.circular(11)),selected:active,selectedTileColor:cs.primary.withValues(alpha:.10),leading:Icon(icon,size:20),title:Text(label,style:TextStyle(fontWeight:active?FontWeight.w800:FontWeight.w600)),onTap:onTap);}
}

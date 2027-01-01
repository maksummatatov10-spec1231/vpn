import 'dart:io';
import 'dart:ui' as ui;

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:image/image.dart' as img;
import 'package:orbit_vpn/bridge.dart';
import 'package:orbit_vpn/main.dart';
import 'package:orbit_vpn/quality.dart';

Json server(String id,String name,{String protocol='vless'}) => {'id':id,'name':name,'host':'node-$id.example.test','port':443,'protocol':protocol,'network':protocol=='hysteria'?'hysteria':'tcp','security':'tls','config':<String,dynamic>{}};
Json group(String id,String name,List<Json> rows) => {'id':id,'name':name,'routing':true,'open':true,'servers':rows};

class Fixture implements Engine {
  Fixture(this.groups,{this.theme='light',this.automatic=false,this.tcpFails=false,this.proxyFails=false});
  final List<Json> groups;
  final String theme;
  final bool automatic,tcpFails,proxyFails;
  final List<Json> probes=[];
  String active='';
  Json get status=>{'active':active,'installed':true,'mode':active.isEmpty?'':'proxy','since':1700000000000};
  @override
  Future<dynamic> call(String path,[Json body=const {}]) async {
    switch(path) {
      case 'load': return {'groups':groups,'theme':theme,'selected':(groups.first['servers'] as List).first['id'],'autoSelect':automatic};
      case 'save': return true;
      case 'status': return status;
      case 'ping':
        probes.add(body);
        final host=body['host'] as String;
        final a=body['attempts'] as int;
        final good=host.startsWith('node-b');
        final values=(tcpFails && body['method']=='tcp'||proxyFails&&proxyMethods.contains(body['method']))?<int?>[null,null,null]:good?<int?>[41,43,42]:<int?>[10,null,154];
        return {'samples':values.take(a).toList(),'elapsed':180,'method':body['method'],if(body['profileRoute']==true) 'scope':'profile'};
      case 'connect':active=body['id'] as String;return {'status':status};
      case 'disconnect':active='';return status;
    }
  }
  @override
  Future<void> close() async {}
}

void main() {
  test('Reliability dominates a quick outlier and jitter breaks ties',(){
    final stable=Quality(samples:[38,39,40],elapsed:130,method:'tcp');
    final outlier=Quality(samples:[1,null,9],elapsed:50,method:'tcp');
    final jitter=Quality(samples:[1,35,147],elapsed:200,method:'tcp');
    expect(stable.compare(outlier),lessThan(0));
    expect(stable.compare(jitter),lessThan(0));
    expect(probeMethod(server('q','UDP',protocol:'hysteria'),'auto'),'get');
  });
  testWidgets('900 profiles are virtualized; auto checks both groups and validates the winner', (tester) async {
    final fixture=Fixture([group('a','Первая',[for(var n=0;n<899;n++)server('a$n','Узел $n')]),group('b','Вторая',[server('b','Лучший')])],automatic:true);
    await tester.binding.setSurfaceSize(const Size(1260,820));
    addTearDown(()=>tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(OrbitApp(engine:fixture));
    await tester.pumpAndSettle();
    final rows=find.byWidgetPredicate((w)=>w.key is ValueKey<String> && (w.key as ValueKey<String>).value.startsWith('server-'));
    expect(rows.evaluate().length,lessThan(35));
    await tester.tap(find.byKey(const ValueKey('connection-toggle')));
    await tester.pumpAndSettle();
    expect(fixture.probes.where((p)=>p['method']=='tcp').length,900);
    expect(fixture.probes.where((p)=>p['method']=='head'),isNotEmpty);
    expect(fixture.active,'b');
    await tester.pumpWidget(const SizedBox());
  });
  testWidgets('Auto probes a balanced profile with its rules rather than its first TCP endpoint', (tester) async {
    final balanced=server('b','Резервный профиль')..['config']={'routing':{'balancers':[{'tag':'pool'}]}};
    final fixture=Fixture([group('a','Профили',[balanced])],automatic:true,tcpFails:true);
    await tester.binding.setSurfaceSize(const Size(1260,820));
    addTearDown(()=>tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(OrbitApp(engine:fixture));await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('connection-toggle')));await tester.pumpAndSettle();
    expect(fixture.probes.single['method'],'head');
    expect(fixture.probes.single['profileRoute'],true);
    expect(fixture.active,'b');
    await tester.pumpWidget(const SizedBox());
  });
  testWidgets('Auto failure offers explicit connection to the selected profile', (tester) async {
    final fixture=Fixture([group('a','Профили',[server('b','Выбранный')])],automatic:true,proxyFails:true);
    await tester.binding.setSurfaceSize(const Size(1260,820));
    addTearDown(()=>tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(OrbitApp(engine:fixture));await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('connection-toggle')));
    // The connection spinner stays active while the modal is awaiting input.
    await tester.pump();await tester.pump(const Duration(milliseconds:300));
    expect(fixture.active,isEmpty);
    expect(find.text('Автовыбор не получил стабильных ответов'),findsOneWidget);
    await tester.tap(find.text('Подтвердить'));await tester.pumpAndSettle();
    expect(fixture.active,'b');
    await tester.pumpWidget(const SizedBox());
  });
  testWidgets('Manual check reports milliseconds on the selected row',(tester)async{
    await tester.binding.setSurfaceSize(const Size(1260,820));
    addTearDown(()=>tester.binding.setSurfaceSize(null));
    final fixture=Fixture([group('b','Подписка',[server('b','Нидерланды')])]);
    await tester.pumpWidget(OrbitApp(engine:fixture));await tester.pumpAndSettle();
    await tester.tap(find.descendant(of:find.byKey(const ValueKey('server-b')),matching:find.byTooltip('Проверить пинг')));await tester.pumpAndSettle();
    expect(find.text('HTTPS HEAD · 42 мс'),findsOneWidget);
    expect(fixture.probes.single['attempts'],3);
    expect(fixture.probes.single['method'],'head');
    expect(find.textContaining('Нидерланды · HTTPS HEAD · 42 мс'),findsOneWidget);
    await tester.pumpWidget(const SizedBox());
  });
  testWidgets('Desktop row uses Xray HEAD even if direct TCP fails',(tester)async{
    await tester.binding.setSurfaceSize(const Size(1260,820));
    addTearDown(()=>tester.binding.setSurfaceSize(null));
    final fixture=Fixture([group('b','Подписка',[server('b','Нидерланды')])],tcpFails:true);
    await tester.pumpWidget(OrbitApp(engine:fixture));await tester.pumpAndSettle();
    await tester.tap(find.descendant(of:find.byKey(const ValueKey('server-b')),matching:find.byTooltip('Проверить пинг')));await tester.pumpAndSettle();
    expect(fixture.probes.map((p)=>p['method']),['head']);
    expect(find.text('HTTPS HEAD · 42 мс'),findsOneWidget);
    expect(find.textContaining('Нидерланды · HTTPS HEAD · 42 мс'),findsOneWidget);
    await tester.pumpWidget(const SizedBox());
  });
  testWidgets('A row can explicitly check ICMP without running a proxy',(tester) async {
    await tester.binding.setSurfaceSize(const Size(1260,820));
    addTearDown(()=>tester.binding.setSurfaceSize(null));
    final fixture=Fixture([group('b','Подписка',[server('b','Нидерланды')])]);
    await tester.pumpWidget(OrbitApp(engine:fixture));await tester.pumpAndSettle();
    final row=find.byKey(const ValueKey('server-b'));
    await tester.tap(find.descendant(of:row,matching:find.byTooltip('Действия')));await tester.pumpAndSettle();
    await tester.tap(find.text('Выбрать метод проверки…'));await tester.pumpAndSettle();
    await tester.tap(find.text('ICMP · эхо-ответ сервера'));await tester.pumpAndSettle();
    expect(fixture.probes.single['method'],'icmp');
    expect(fixture.probes.single.containsKey('config'),isFalse);
    expect(find.descendant(of:row,matching:find.text('ICMP · 42 мс')),findsOneWidget);
    await tester.tap(find.descendant(of:row,matching:find.text('ICMP · 42 мс')));await tester.pumpAndSettle();
    await tester.tap(find.text('Повторить'));await tester.pumpAndSettle();
    expect(fixture.probes.map((p)=>p['method']),['icmp','icmp']);
    await tester.pumpWidget(const SizedBox());
  });
  test('Proxy checks explicitly distinguish a balancer from an individual node', () {
    final result=Quality(samples:[42],elapsed:42,method:'head',balanced:true);
    expect(result.detail, contains('HTTPS через первый узел'));
    expect(result.detail, contains('Балансировщик в этой проверке не участвует'));
  });
  for (final (name,size,mobile,theme) in [
    ('orbit-desktop',const Size(1320,820),false,'light'),
    ('orbit-phone',const Size(390,844),true,'dark'),
  ]) {
    testWidgets('Visual layout $name',(tester) async {
      await tester.binding.setSurfaceSize(size);
      addTearDown(()=>tester.binding.setSurfaceSize(null));
      final capture=Platform.environment['ORBIT_CAPTURE']=='1';
      if(capture && Platform.isWindows) {
        await tester.runAsync(() async {
          final path=File('${Platform.environment['WINDIR']}/Fonts/segoeui.ttf');
          if(path.existsSync()){ final loader=FontLoader('Segoe UI')..addFont(path.readAsBytes().then(ByteData.sublistView));await loader.load(); }
          final icons=Platform.environment['ORBIT_MATERIAL_ICONS'];
          if(icons!=null){final loader=FontLoader('MaterialIcons')..addFont(File(icons).readAsBytes().then(ByteData.sublistView));await loader.load();}
        });
      }
      final fixture=Fixture([group('a','Европа · Основная',[server('b','Нидерланды'),server('b2','Германия'),server('b3','Франция'),server('b4','Финляндия')]),group('b','Резервные узлы',[server('b5','Швеция'),server('b6','Польша')])],theme:theme);
      final key=GlobalKey();
      await tester.pumpWidget(RepaintBoundary(key:key,child:OrbitApp(engine:fixture,mobile:mobile)));
      await tester.pumpAndSettle();
      expect(tester.takeException(),isNull);
      expect(find.byKey(const ValueKey('connection-toggle')),findsOneWidget);
      if(capture) {
        await tester.runAsync(() async {
          final pic=await (key.currentContext!.findRenderObject() as RenderRepaintBoundary).toImage();
          final bytes=(await pic.toByteData(format:ui.ImageByteFormat.png))!.buffer.asUint8List();pic.dispose();
          final dir=Directory('build/visuals')..createSync(recursive:true);
          File('${dir.path}/$name.png').writeAsBytesSync(bytes);
          final image=img.decodePng(bytes)!;
          File('${dir.path}/$name.jpg').writeAsBytesSync(img.encodeJpg(img.copyResize(image,width:mobile?320:650),quality:49));
        });
      }
      await tester.pumpWidget(const SizedBox());
    });
  }
}

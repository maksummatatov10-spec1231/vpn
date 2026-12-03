import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:orbit_vpn/bridge.dart';
import 'package:orbit_vpn/main.dart';

class FakeEngine implements Engine {
  Json? saved;
  @override
  Future<dynamic> call(String path, [Json body = const {}]) async {
    switch (path) {
      case 'load': return saved;
      case 'status': return {'active':'','installed':true};
      case 'save': saved=body; return true;
      case 'import': return {'skipped':0,'profiles':[{'name':'Тестовый сервер','host':'example.test','port':443,'protocol':'vless','network':'tcp','security':'none','config':<String,dynamic>{}}]};
      default: throw StateError(path);
    }
  }
  @override
  Future<void> close() async {}
}

void main() {
  testWidgets('Creates and persists a named group and shows settings', (tester) async {
    final engine = FakeEngine();
    await tester.binding.setSurfaceSize(const Size(1230, 820));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(OrbitApp(engine:engine));
    await tester.pumpAndSettle();
    expect(find.text('Здесь будут ваши группы'),findsOneWidget);
    await tester.tap(find.text('Новая группа'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextFormField),'Моя группа');
    await tester.tap(find.text('Готово'));
    await tester.pumpAndSettle();
    expect(find.text('Моя группа'),findsOneWidget);
    await tester.pump(const Duration(milliseconds:250));
    expect((engine.saved!['groups'] as List).single['name'],'Моя группа');
    await tester.tap(find.text('Настройки'));
    await tester.pumpAndSettle();
    expect(find.text('Подключаться при запуске'),findsOneWidget);
    await tester.pumpWidget(const SizedBox());
  });
}

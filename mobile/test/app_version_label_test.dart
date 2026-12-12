import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:package_info_plus/package_info_plus.dart';
import 'package:traces/src/widgets/app_version_label.dart';

void main() {
  testWidgets('AppVersionLabel shows the installed version', (tester) async {
    PackageInfo.setMockInitialValues(
      appName: 'TRACES',
      packageName: 'xyz.vandijke.traces',
      version: '1.60.4',
      buildNumber: '498',
      buildSignature: '',
    );

    await tester.pumpWidget(
      const MaterialApp(home: Scaffold(body: AppVersionLabel())),
    );
    await tester.pumpAndSettle();

    expect(find.text('Version 1.60.4 (498)'), findsOneWidget);
  });

  testWidgets('AppVersionLabel stays empty while loading', (tester) async {
    await tester.pumpWidget(
      const MaterialApp(home: Scaffold(body: AppVersionLabel())),
    );

    expect(find.byType(Text), findsNothing);
    await tester.pumpAndSettle();
  });
}

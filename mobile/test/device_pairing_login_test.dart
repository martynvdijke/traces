import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/api/api_client.dart';
import 'package:traces/src/data/api/device_pairing.dart';
import 'package:traces/src/data/storage/app_storage.dart';
import 'package:traces/src/data/storage/key_value_store.dart';
import 'package:traces/src/features/auth/login_screen.dart';
import 'package:traces/src/state/providers.dart';

class _FakeApiClient extends ApiClient {
  bool csrfEnsured = false;

  @override
  Future<String?> ensureCsrfToken() async {
    csrfEnsured = true;
    return 'csrf-token';
  }
}

class _FakePairingClient extends DevicePairingClient {
  _FakePairingClient({required this.startResult, required this.pollResults});

  final DevicePairingStart startResult;
  final List<DevicePairingPollResult> pollResults;
  int pollCalls = 0;
  final List<String> startedServers = [];
  final List<String> polledDeviceCodes = [];

  @override
  Future<DevicePairingStart> start(
    String serverUrl, {
    String? deviceName,
  }) async {
    startedServers.add(serverUrl);
    return startResult;
  }

  @override
  Future<DevicePairingPollResult> poll(
    String serverUrl,
    String deviceCode,
  ) async {
    pollCalls++;
    polledDeviceCodes.add(deviceCode);
    if (pollResults.isEmpty) {
      return const DevicePairingPollResult(
        status: DevicePairingPollStatus.pending,
      );
    }
    final index = pollCalls - 1;
    return pollResults[index < pollResults.length
        ? index
        : pollResults.length - 1];
  }
}

const _start = DevicePairingStart(
  deviceCode: 'device-code-abc',
  userCode: 'K7M4QX',
  verificationUri: 'https://traces.test/auth/device',
  verificationUriComplete: 'https://traces.test/auth/device?code=K7M4QX',
  expiresIn: 600,
  interval: 2,
);

InMemoryKeyValueStore _seededStore() =>
    InMemoryKeyValueStore()
      ..values[AppStorage.serverUrlKey] = 'https://traces.test';

Future<void> _scrollToKey(WidgetTester tester, Key key) async {
  await tester.scrollUntilVisible(
    find.byKey(key),
    120,
    scrollable: find.byType(Scrollable).first,
  );
  await tester.pump(const Duration(milliseconds: 200));
}

void main() {
  testWidgets(
    'pairing card shows the 6-char code, opens browser, copies and signs in',
    (tester) async {
      final store = _seededStore();
      final api = _FakeApiClient();
      final pairing = _FakePairingClient(
        startResult: _start,
        pollResults: const [
          DevicePairingPollResult(status: DevicePairingPollStatus.pending),
          DevicePairingPollResult(
            status: DevicePairingPollStatus.approved,
            token: 'session-from-pairing',
            user: DevicePairingUser(
              id: 7,
              name: 'Alex Family',
              username: 'alex',
              email: 'alex@example.com',
              role: 'user',
            ),
          ),
        ],
      );
      Uri? openedUri;
      String? copiedText;
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async {
            if (call.method == 'Clipboard.setData') {
              copiedText = (call.arguments as Map)['text'] as String?;
            }
            return null;
          });
      addTearDown(() {
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
            .setMockMethodCallHandler(SystemChannels.platform, null);
      });

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            keyValueStoreProvider.overrideWithValue(store),
            authControllerProvider.overrideWith(
              () => AuthController(apiClient: api),
            ),
            devicePairingClientProvider.overrideWithValue(pairing),
            pairingBrowserOpenerProvider.overrideWithValue((uri) async {
              openedUri = uri;
              return true;
            }),
          ],
          child: const MaterialApp(home: LoginScreen()),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('login-device-code')), findsOneWidget);
      await tester.tap(find.byKey(const Key('login-device-code')));
      await tester.pump();
      await tester.pump();

      expect(find.byKey(const Key('pairing-card')), findsOneWidget);
      expect(find.text('K7M-4QX'), findsOneWidget);
      expect(
        find.textContaining(
          'open https://traces.test/auth/device and enter this code',
        ),
        findsOneWidget,
      );
      expect(pairing.startedServers, ['https://traces.test']);

      await _scrollToKey(tester, const Key('pairing-open-browser'));
      await tester.tap(find.byKey(const Key('pairing-open-browser')));
      await tester.pump();
      expect(
        openedUri.toString(),
        'https://traces.test/auth/device?code=K7M4QX',
      );

      await _scrollToKey(tester, const Key('pairing-copy-code'));
      await tester.tap(find.byKey(const Key('pairing-copy-code')));
      await tester.pump();
      expect(copiedText, 'K7M4QX');

      // First poll: pending; second poll: approved.
      await tester.pump(const Duration(seconds: 2));
      await tester.pump();
      expect(pairing.pollCalls, 1);
      expect(find.textContaining('Waiting for approval'), findsOneWidget);

      await tester.pump(const Duration(seconds: 2));
      await tester.pumpAndSettle();

      expect(pairing.pollCalls, 2);
      expect(api.csrfEnsured, isTrue);
      expect(store.values[AppStorage.sessionCookieKey], 'session-from-pairing');
      expect(find.byKey(const Key('pairing-card')), findsNothing);
    },
  );

  testWidgets('cancel stops polling and hides the pairing card', (
    tester,
  ) async {
    final store = _seededStore();
    final api = _FakeApiClient();
    final pairing = _FakePairingClient(
      startResult: _start,
      pollResults: const [
        DevicePairingPollResult(status: DevicePairingPollStatus.pending),
      ],
    );

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          keyValueStoreProvider.overrideWithValue(store),
          authControllerProvider.overrideWith(
            () => AuthController(apiClient: api),
          ),
          devicePairingClientProvider.overrideWithValue(pairing),
          pairingBrowserOpenerProvider.overrideWithValue((uri) async => true),
        ],
        child: const MaterialApp(home: LoginScreen()),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('login-device-code')));
    await tester.pump();
    await tester.pump();
    await tester.pump(const Duration(seconds: 2));
    await tester.pump();
    expect(pairing.pollCalls, 1);

    await _scrollToKey(tester, const Key('pairing-cancel'));
    await tester.tap(find.byKey(const Key('pairing-cancel')));
    await tester.pump();
    expect(find.byKey(const Key('pairing-card')), findsNothing);
    await tester.pump(const Duration(seconds: 5));
    expect(pairing.pollCalls, 1);
    expect(store.values[AppStorage.sessionCookieKey], isNull);
  });

  testWidgets('denied pairing surfaces an error and stops polling', (
    tester,
  ) async {
    final store = _seededStore();
    final api = _FakeApiClient();
    final pairing = _FakePairingClient(
      startResult: _start,
      pollResults: const [
        DevicePairingPollResult(status: DevicePairingPollStatus.accessDenied),
      ],
    );

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          keyValueStoreProvider.overrideWithValue(store),
          authControllerProvider.overrideWith(
            () => AuthController(apiClient: api),
          ),
          devicePairingClientProvider.overrideWithValue(pairing),
          pairingBrowserOpenerProvider.overrideWithValue((uri) async => true),
        ],
        child: const MaterialApp(home: LoginScreen()),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('login-device-code')));
    await tester.pump();
    await tester.pump();
    await tester.pump(const Duration(seconds: 2));
    await tester.pump();

    expect(find.textContaining('denied'), findsOneWidget);
    expect(pairing.pollCalls, 1);
    await tester.pump(const Duration(seconds: 5));
    expect(pairing.pollCalls, 1);
  });
}

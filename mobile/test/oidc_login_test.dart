import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/api/api_client.dart';
import 'package:traces/src/data/api/api_exception.dart';
import 'package:traces/src/data/storage/app_storage.dart';
import 'package:traces/src/data/storage/key_value_store.dart';
import 'package:traces/src/features/auth/login_screen.dart';
import 'package:traces/src/state/providers.dart';

class _FakeApiClient extends ApiClient {
  String? exchangeResult;
  Object? exchangeError;
  bool csrfEnsured = false;
  final List<String> exchangedCodes = <String>[];

  @override
  Future<String?> exchangeMobileCode(String code) async {
    exchangedCodes.add(code);
    final error = exchangeError;
    if (error != null) throw error;
    return exchangeResult;
  }

  @override
  Future<String?> ensureCsrfToken() async {
    csrfEnsured = true;
    return 'csrf-token';
  }
}

InMemoryKeyValueStore _seededStore() => InMemoryKeyValueStore()
  ..values[AppStorage.serverUrlKey] = 'https://traces.test'
  ..values[AppStorage.oidcEnabledKey] = 'true';

void main() {
  testWidgets('SSO button opens the Custom Tab handshake and completes login',
      (tester) async {
    final store = _seededStore();
    final api = _FakeApiClient()..exchangeResult = 'session-from-exchange';
    String? openedUrl;
    String? openedScheme;

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          keyValueStoreProvider.overrideWithValue(store),
          authControllerProvider.overrideWith(
            () => AuthController(apiClient: api),
          ),
          oidcBrowserAuthenticatorProvider.overrideWithValue(
            ({required String url, required String callbackUrlScheme}) async {
              openedUrl = url;
              openedScheme = callbackUrlScheme;
              return 'traces://auth?code=one-time-code';
            },
          ),
        ],
        child: const MaterialApp(home: LoginScreen()),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('login-oidc')), findsOneWidget);
    await tester.tap(find.byKey(const Key('login-oidc')));
    await tester.pumpAndSettle();

    expect(openedUrl, 'https://traces.test/api/auth/oidc/login?mobile=1');
    expect(openedScheme, 'traces');
    expect(api.exchangedCodes, ['one-time-code']);
    expect(api.csrfEnsured, isTrue);
    expect(store.values[AppStorage.sessionCookieKey], 'session-from-exchange');
  });

  testWidgets('callback error query is surfaced without calling the exchange',
      (tester) async {
    final store = _seededStore();
    final api = _FakeApiClient()..exchangeResult = 'unused';

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          keyValueStoreProvider.overrideWithValue(store),
          authControllerProvider.overrideWith(
            () => AuthController(apiClient: api),
          ),
          oidcBrowserAuthenticatorProvider.overrideWithValue(
            ({required String url, required String callbackUrlScheme}) async =>
                'traces://auth?error=Verified%20email%20required',
          ),
        ],
        child: const MaterialApp(home: LoginScreen()),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('login-oidc')));
    await tester.pumpAndSettle();

    expect(api.exchangedCodes, isEmpty);
    expect(
      find.textContaining('Verified email required'),
      findsOneWidget,
    );
    expect(store.values[AppStorage.sessionCookieKey], isNull);
  });

  testWidgets('browser cancellation returns to login with a clear message',
      (tester) async {
    final store = _seededStore();
    final api = _FakeApiClient();

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          keyValueStoreProvider.overrideWithValue(store),
          authControllerProvider.overrideWith(
            () => AuthController(apiClient: api),
          ),
          oidcBrowserAuthenticatorProvider.overrideWithValue(
            ({required String url, required String callbackUrlScheme}) async {
              throw PlatformException(code: 'CANCELED');
            },
          ),
        ],
        child: const MaterialApp(home: LoginScreen()),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('login-oidc')));
    await tester.pumpAndSettle();

    expect(find.text('SSO sign-in was cancelled.'), findsOneWidget);
    expect(api.exchangedCodes, isEmpty);
  });

  testWidgets('callback without a code is rejected', (tester) async {
    final store = _seededStore();
    final api = _FakeApiClient();

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          keyValueStoreProvider.overrideWithValue(store),
          authControllerProvider.overrideWith(
            () => AuthController(apiClient: api),
          ),
          oidcBrowserAuthenticatorProvider.overrideWithValue(
            ({required String url, required String callbackUrlScheme}) async =>
                'traces://auth',
          ),
        ],
        child: const MaterialApp(home: LoginScreen()),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('login-oidc')));
    await tester.pumpAndSettle();

    expect(find.text('SSO sign-in did not return a code.'), findsOneWidget);
    expect(api.exchangedCodes, isEmpty);
  });

  group('ApiClient.exchangeMobileCode', () {
    ApiClient clientWith(_FakeAdapter adapter) {
      final dio = Dio(BaseOptions(baseUrl: 'https://traces.test'));
      dio.httpClientAdapter = adapter;
      return ApiClient(baseUrl: 'https://traces.test', dio: dio);
    }

    test('posts the code and parses the session field', () async {
      final adapter = _FakeAdapter(
        200,
        const {'session': 'cookie-value'},
      );
      final client = clientWith(adapter);
      final session = await client.exchangeMobileCode('otc');
      expect(session, 'cookie-value');
      expect(adapter.lastPath, '/api/auth/mobile/exchange');
      expect(adapter.lastData, {'code': 'otc'});
    });

    test('rejects a consumed or expired code with ApiException', () async {
      final adapter = _FakeAdapter(
        400,
        const {'error': 'Invalid or expired code'},
      );
      final client = clientWith(adapter);
      await expectLater(
        client.exchangeMobileCode('spent'),
        throwsA(
          isA<ApiException>()
              .having((e) => e.statusCode, 'statusCode', 400)
              .having((e) => e.message, 'message', 'Invalid or expired code'),
        ),
      );
    });
  });
}

class _FakeAdapter implements HttpClientAdapter {
  _FakeAdapter(this.statusCode, this.body);

  final int statusCode;
  final Object body;
  String? lastPath;
  Object? lastData;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    lastPath = options.path;
    lastData = options.data;
    return ResponseBody.fromString(
      jsonEncode(body),
      statusCode,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

import 'package:firebase_core/firebase_core.dart';
import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/api/api_client.dart';
import 'package:traces/src/data/storage/app_storage.dart';
import 'package:traces/src/data/storage/key_value_store.dart';
import 'package:traces/src/notifications/push_providers.dart';
import 'package:traces/src/notifications/push_service.dart';
import 'package:traces/src/state/providers.dart';

const _usableConfig = <String, dynamic>{
  'enabled': true,
  'firebase': {
    'api_key': 'key',
    'app_id': 'app-id',
    'messaging_sender_id': 'sender',
    'project_id': 'project',
  },
};

class _FakeAuthController extends AuthController {
  @override
  AuthState build() => const AuthState(
    status: AuthStatus.authenticated,
    serverUrl: 'https://traces.test',
    username: 'demo',
  );
}

class _FakeApiClient extends ApiClient {
  final List<String> registered = <String>[];

  @override
  Future<Map<String, dynamic>> fetchPushConfig() async => _usableConfig;

  @override
  Future<void> registerPushDevice({
    required String token,
    required String platform,
    required String deviceName,
    required String appVersion,
  }) async {
    registered.add(token);
  }

  @override
  Future<void> unregisterPushDevice(String token) async {}
}

class _FakeMessaging extends PushMessaging {
  AuthorizationStatus permission = AuthorizationStatus.authorized;
  bool started = false;
  int permissionRequests = 0;

  @override
  bool get isStarted => started;

  @override
  Stream<RemoteMessage> get foregroundMessages =>
      const Stream<RemoteMessage>.empty();

  @override
  Stream<String> get tokenRefreshes => const Stream<String>.empty();

  @override
  Future<bool> start(FirebaseOptions options) async {
    started = true;
    return true;
  }

  @override
  Future<AuthorizationStatus> requestPermission() async {
    permissionRequests++;
    return permission;
  }

  @override
  Future<String?> readToken() async => 'device-token';

  @override
  Future<void> deleteToken() async {}
}

Future<ProviderContainer> _pumpController(
  InMemoryKeyValueStore store,
  _FakeMessaging messaging,
) async {
  final api = _FakeApiClient();
  final service = PushService(
    api,
    AppStorage(store),
    messaging: messaging,
  );
  final container = ProviderContainer(
    overrides: [
      pushServiceProvider.overrideWithValue(service),
      authControllerProvider.overrideWith(_FakeAuthController.new),
    ],
  );
  addTearDown(container.dispose);
  container.listen(notificationControllerProvider, (_, _) {});
  await Future<void>.delayed(Duration.zero);
  await Future<void>.delayed(Duration.zero);
  return container;
}

void main() {
  test('refresh auto-enables and reports enabled when no choice was stored', () async {
    final store = InMemoryKeyValueStore();
    final messaging = _FakeMessaging();

    final container = await _pumpController(store, messaging);
    final state = container.read(notificationControllerProvider);

    expect(state.available, isTrue);
    expect(state.enabled, isTrue);
    expect(messaging.permissionRequests, 1);
    expect(store.values[AppStorage.pushEnabledKey], 'true');
  });

  test('refresh keeps an explicit opt-out off and does not prompt', () async {
    final store = InMemoryKeyValueStore()
      ..values[AppStorage.pushEnabledKey] = 'false';
    final messaging = _FakeMessaging();

    final container = await _pumpController(store, messaging);
    final state = container.read(notificationControllerProvider);

    expect(state.available, isTrue);
    expect(state.enabled, isFalse);
    expect(messaging.permissionRequests, 0);
    expect(store.values[AppStorage.pushEnabledKey], 'false');
  });
}

import 'dart:async';

import 'package:firebase_core/firebase_core.dart';
import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/api/api_client.dart';
import 'package:traces/src/data/storage/app_storage.dart';
import 'package:traces/src/data/storage/key_value_store.dart';
import 'package:traces/src/notifications/push_service.dart';

const _usableConfig = <String, dynamic>{
  'enabled': true,
  'firebase': {
    'api_key': 'key',
    'app_id': 'app-id',
    'messaging_sender_id': 'sender',
    'project_id': 'project',
  },
};

class _FakeApiClient extends ApiClient {
  Map<String, dynamic> config = _usableConfig;
  final List<String> registered = <String>[];
  final List<String> unregistered = <String>[];
  int configFetches = 0;

  @override
  Future<Map<String, dynamic>> fetchPushConfig() async {
    configFetches++;
    return config;
  }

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
  Future<void> unregisterPushDevice(String token) async {
    unregistered.add(token);
  }
}

class _FakeMessaging extends PushMessaging {
  AuthorizationStatus permission = AuthorizationStatus.authorized;
  String? token = 'device-token';
  bool started = false;
  bool startResult = true;
  int startCalls = 0;
  int permissionRequests = 0;
  int deleteTokenCalls = 0;
  final List<FirebaseOptions> startedWith = <FirebaseOptions>[];

  @override
  bool get isStarted => started;

  @override
  Stream<RemoteMessage> get foregroundMessages =>
      const Stream<RemoteMessage>.empty();

  @override
  Stream<String> get tokenRefreshes => const Stream<String>.empty();

  @override
  Future<bool> start(FirebaseOptions options) async {
    startCalls++;
    startedWith.add(options);
    if (startResult) started = true;
    return startResult;
  }

  @override
  Future<AuthorizationStatus> requestPermission() async {
    permissionRequests++;
    return permission;
  }

  @override
  Future<String?> readToken() async => token;

  @override
  Future<void> deleteToken() async {
    deleteTokenCalls++;
    token = null;
  }
}

void main() {
  group('AppStorage push choice', () {
    test('is null until chosen, then follows the stored value', () async {
      final store = InMemoryKeyValueStore();
      final storage = AppStorage(store);

      expect(await storage.readPushChoice(), isNull);
      await storage.writePushEnabled(true);
      expect(await storage.readPushChoice(), isTrue);
      await storage.writePushEnabled(false);
      expect(await storage.readPushChoice(), isFalse);
    });
  });

  group('PushService.ensureEnabled', () {
    late InMemoryKeyValueStore store;
    late AppStorage storage;
    late _FakeApiClient api;
    late _FakeMessaging messaging;
    late PushService service;

    setUp(() {
      store = InMemoryKeyValueStore();
      storage = AppStorage(store);
      api = _FakeApiClient();
      messaging = _FakeMessaging();
      service = PushService(api, storage, messaging: messaging);
    });

    tearDown(() => service.dispose());

    test('auto-enables and saves true when no choice was stored', () async {
      final result = await service.ensureEnabled();

      expect(result, isTrue);
      expect(messaging.permissionRequests, 1);
      expect(api.registered, ['device-token']);
      expect(store.values[AppStorage.pushEnabledKey], 'true');
    });

    test('leaves an explicit opt-out off without requesting permission', () async {
      store.values[AppStorage.pushEnabledKey] = 'false';

      final result = await service.ensureEnabled();

      expect(result, isFalse);
      expect(messaging.permissionRequests, 0);
      expect(messaging.startCalls, 0);
      expect(api.configFetches, 0);
      expect(api.registered, isEmpty);
      expect(store.values[AppStorage.pushEnabledKey], 'false');
    });

    test('restores a saved opt-in without requesting permission again', () async {
      store.values[AppStorage.pushEnabledKey] = 'true';

      final result = await service.ensureEnabled();
      await Future<void>.delayed(Duration.zero);

      expect(result, isTrue);
      expect(messaging.permissionRequests, 0);
      expect(api.registered, ['device-token']);
      expect(store.values[AppStorage.pushEnabledKey], 'true');
    });

    test('saves false and skips registration when permission is denied', () async {
      messaging.permission = AuthorizationStatus.denied;

      final result = await service.ensureEnabled();

      expect(result, isFalse);
      expect(messaging.permissionRequests, 1);
      expect(api.registered, isEmpty);
      expect(store.values[AppStorage.pushEnabledKey], 'false');
    });

    test('shares one in-flight run between concurrent callers', () async {
      final gate = Completer<void>();
      final slowApi = _SlowApiClient(gate.future);
      final slowService = PushService(
        slowApi,
        storage,
        messaging: messaging,
      );
      addTearDown(slowService.dispose);

      final first = slowService.ensureEnabled();
      final second = slowService.ensureEnabled();
      gate.complete();
      final results = await Future.wait([first, second]);

      expect(results, [true, true]);
      expect(slowApi.configFetches, 1);
      expect(messaging.permissionRequests, 1);
      expect(store.values[AppStorage.pushEnabledKey], 'true');
    });
  });

  group('PushService.disable and sign-out', () {
    late InMemoryKeyValueStore store;
    late AppStorage storage;
    late _FakeApiClient api;
    late _FakeMessaging messaging;
    late PushService service;

    setUp(() async {
      store = InMemoryKeyValueStore();
      storage = AppStorage(store);
      api = _FakeApiClient();
      messaging = _FakeMessaging()..started = true;
      store.values[AppStorage.pushEnabledKey] = 'true';
      service = PushService(api, storage, messaging: messaging);
    });

    tearDown(() => service.dispose());

    test('disable unregisters, deletes the token and saves false', () async {
      await service.disable();

      expect(api.unregistered, ['device-token']);
      expect(messaging.deleteTokenCalls, 1);
      expect(store.values[AppStorage.pushEnabledKey], 'false');
    });

    test('sign-out unregisters without changing the saved choice', () async {
      await service.unregisterForSignOut();

      expect(api.unregistered, ['device-token']);
      expect(store.values[AppStorage.pushEnabledKey], 'true');
    });
  });
}

class _SlowApiClient extends _FakeApiClient {
  _SlowApiClient(this.gate);

  final Future<void> gate;

  @override
  Future<Map<String, dynamic>> fetchPushConfig() async {
    await gate;
    return super.fetchPushConfig();
  }
}

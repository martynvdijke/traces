import 'dart:async';

import 'package:firebase_core/firebase_core.dart';
import 'package:firebase_messaging/firebase_messaging.dart';
import 'package:flutter/foundation.dart';

import '../data/api/api_client.dart';
import '../data/api/api_exception.dart';
import '../data/models/push_config.dart';
import '../data/storage/app_storage.dart';

/// The app version, passed by the Flutter tool from pubspec.yaml. Used only as
/// a label in the server's device list.
const String _appVersion = String.fromEnvironment(
  'FLUTTER_BUILD_NAME',
  defaultValue: 'unknown',
);

/// Registered before `runApp`. It only logs: a notification-payload message is
/// drawn by the system tray, and data messages are handled when the app opens.
@pragma('vm:entry-point')
Future<void> firebaseMessagingBackgroundHandler(RemoteMessage message) async {
  debugPrint('Push message received in the background: ${message.messageId}');
}

/// The Firebase Cloud Messaging calls [PushService] makes. Kept behind a small
/// interface so tests can drive permission and token outcomes without a
/// Firebase app.
class PushMessaging {
  const PushMessaging();

  /// Whether Firebase has already been started for this process.
  bool get isStarted => Firebase.apps.isNotEmpty;

  Stream<RemoteMessage> get foregroundMessages => FirebaseMessaging.onMessage;

  Stream<String> get tokenRefreshes =>
      // ignore: deprecated_member_use
      FirebaseMessaging.instance.onTokenRefresh;

  Future<bool> start(FirebaseOptions options) async {
    if (isStarted) return true;
    try {
      await Firebase.initializeApp(options: options);
    } on FirebaseException catch (error) {
      if (error.code != 'duplicate-app') {
        debugPrint('Firebase could not start: ${error.message ?? error.code}');
        return false;
      }
    } catch (error) {
      debugPrint('Firebase could not start: $error');
      return false;
    }
    return true;
  }

  Future<AuthorizationStatus> requestPermission() async =>
      (await FirebaseMessaging.instance.requestPermission()).authorizationStatus;

  Future<String?> readToken() async {
    try {
      // ignore: deprecated_member_use
      final token = await FirebaseMessaging.instance.getToken();
      final value = token?.trim() ?? '';
      return value.isEmpty ? null : value;
    } catch (error) {
      debugPrint('Push token could not be read: $error');
      return null;
    }
  }

  Future<void> deleteToken() async {
    try {
      // ignore: deprecated_member_use
      await FirebaseMessaging.instance.deleteToken();
    } catch (error) {
      debugPrint('Push token could not be deleted: $error');
    }
  }
}

/// Starts Firebase Cloud Messaging from configuration fetched at runtime, so
/// no google-services.json is needed in the build.
///
/// The server's admin settings supply the FirebaseOptions; this service only
/// starts Firebase, asks for permission, and keeps the registration token in
/// sync with `/api/push/devices`.
class PushService {
  PushService(
    this._api,
    this._storage, {
    PushMessaging messaging = const PushMessaging(),
  }) : _messaging = messaging; // ignore: prefer_initializing_formals

  final ApiClient _api;
  final AppStorage _storage;
  final PushMessaging _messaging;

  final _foreground = StreamController<RemoteMessage>.broadcast();
  StreamSubscription<RemoteMessage>? _foregroundSub;
  StreamSubscription<String>? _tokenRefreshSub;
  Future<bool>? _ensuring;

  /// Messages that arrive while the app is in the foreground.
  Stream<RemoteMessage> get foregroundMessages => _foreground.stream;

  bool get isAvailable => _messaging.isStarted;

  String get platform => switch (defaultTargetPlatform) {
    TargetPlatform.android => 'android',
    TargetPlatform.iOS => 'ios',
    _ => defaultTargetPlatform.name.toLowerCase(),
  };

  /// A label the server can show in its device list.
  String get deviceName => switch (defaultTargetPlatform) {
    TargetPlatform.android => 'Android device',
    TargetPlatform.iOS => 'iPhone',
    _ => defaultTargetPlatform.name,
  };

  /// Reads `/push/config`; a missing or unreachable endpoint means push is not
  /// offered on this server, which is never an error the UI has to show.
  Future<PushConfig?> fetchConfig() async {
    try {
      return PushConfig.fromJson(await _api.fetchPushConfig());
    } catch (error) {
      debugPrint('Push configuration could not be read: $error');
      return null;
    }
  }

  /// Restores push for a device that had it switched on: starts Firebase and
  /// refreshes the token registration without prompting again.
  Future<bool> restore() async {
    if (!await _readEnabled()) return false;
    final config = await fetchConfig();
    if (config == null || !config.usable) return false;
    if (!await _initialize(config)) return false;
    final token = await _token();
    if (token != null) unawaited(_register(token));
    return true;
  }

  /// Prepares push for an authenticated session while honoring the persisted
  /// choice. An explicit `false` is left alone without prompting; `true`
  /// restores the existing registration; `null` (never chosen) turns push on
  /// automatically and saves the outcome. Concurrent callers share one run.
  Future<bool> ensureEnabled() async {
    final pending = _ensuring;
    if (pending != null) return pending;
    final future = _ensureEnabled();
    _ensuring = future;
    try {
      return await future;
    } finally {
      if (identical(_ensuring, future)) _ensuring = null;
    }
  }

  Future<bool> _ensureEnabled() async {
    final choice = await _readChoice();
    if (choice == false) return false;
    if (choice == true) return restore();
    return enable();
  }

  /// Turns push on: starts Firebase, asks for permission, registers this
  /// device's token and remembers the choice. Returns false when the server has
  /// no usable configuration, permission is denied, or the token cannot be
  /// obtained. A denied permission is remembered as an explicit opt-out.
  Future<bool> enable() async {
    final config = await fetchConfig();
    if (config == null || !config.usable) return false;
    // Do not attach the token-refresh registration until permission is granted.
    if (!await _initialize(config, registerTokens: false)) return false;

    var permission = AuthorizationStatus.authorized;
    try {
      permission = await _messaging.requestPermission();
    } catch (error) {
      debugPrint('Notification permission could not be requested: $error');
    }
    if (permission == AuthorizationStatus.denied) {
      await _writeEnabled(false);
      return false;
    }

    _listen(registerTokens: true);
    final token = await _token();
    if (token == null) return false;
    if (!await _register(token)) return false;
    await _writeEnabled(true);
    return true;
  }

  /// Turns push off: removes the token from the server and from Firebase, then
  /// remembers the choice.
  Future<void> disable() async {
    final token = await _token();
    if (token != null) {
      try {
        await _api.unregisterPushDevice(token);
      } catch (error) {
        debugPrint('Push token could not be removed from the server: $error');
      }
    }
    await _tokenRefreshSub?.cancel();
    _tokenRefreshSub = null;
    if (_messaging.isStarted) {
      await _messaging.deleteToken();
    }
    await _writeEnabled(false);
  }

  /// Sign-out helper: drops this device's registration but keeps the user's
  /// choice, so the next sign-in registers again.
  Future<void> unregisterForSignOut() async {
    final token = await _token();
    if (token == null) return;
    try {
      await _api.unregisterPushDevice(token);
    } catch (error) {
      debugPrint('Push token could not be removed on sign-out: $error');
    }
  }

  /// The stored choice, but only true while the server still offers push.
  Future<bool> isEnabled({PushConfig? config}) async {
    if (!await _readEnabled()) return false;
    final resolved = config ?? await fetchConfig();
    return resolved?.usable ?? false;
  }

  void dispose() {
    _foregroundSub?.cancel();
    _tokenRefreshSub?.cancel();
    _foreground.close();
  }

  Future<bool> _initialize(
    PushConfig config, {
    bool registerTokens = true,
  }) async {
    final started = await _messaging.start(
      FirebaseOptions(
        apiKey: config.apiKey,
        appId: config.appId,
        messagingSenderId: config.messagingSenderId,
        projectId: config.projectId,
      ),
    );
    if (!started) return false;
    _listen(registerTokens: registerTokens);
    return true;
  }

  void _listen({required bool registerTokens}) {
    _foregroundSub ??= _messaging.foregroundMessages.listen(_foreground.add);
    if (registerTokens) {
      _tokenRefreshSub ??= _messaging.tokenRefreshes.listen(
        (token) => unawaited(_register(token)),
      );
    }
  }

  Future<String?> _token() async {
    if (!_messaging.isStarted) return null;
    return _messaging.readToken();
  }

  Future<bool> _register(String token) async {
    try {
      await _api.registerPushDevice(
        token: token,
        platform: platform,
        deviceName: deviceName,
        appVersion: _appVersion,
      );
      return true;
    } on ApiException catch (error) {
      debugPrint('Push token could not be registered: ${error.message}');
      return false;
    } catch (error) {
      debugPrint('Push token could not be registered: $error');
      return false;
    }
  }

  Future<bool?> _readChoice() async {
    try {
      return await _storage.readPushChoice();
    } catch (error) {
      debugPrint('Notification setting could not be read: $error');
      return false;
    }
  }

  Future<bool> _readEnabled() async => (await _readChoice()) == true;

  Future<void> _writeEnabled(bool value) async {
    try {
      await _storage.writePushEnabled(value);
    } catch (error) {
      debugPrint('Notification setting could not be saved: $error');
    }
  }
}

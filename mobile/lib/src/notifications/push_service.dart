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

/// Starts Firebase Cloud Messaging from configuration fetched at runtime, so
/// no google-services.json is needed in the build.
///
/// The server's admin settings supply the FirebaseOptions; this service only
/// starts Firebase, asks for permission, and keeps the registration token in
/// sync with `/api/push/devices`.
class PushService {
  PushService(this._api, this._storage);

  final ApiClient _api;
  final AppStorage _storage;

  final _foreground = StreamController<RemoteMessage>.broadcast();
  StreamSubscription<RemoteMessage>? _foregroundSub;
  StreamSubscription<String>? _tokenRefreshSub;

  /// Messages that arrive while the app is in the foreground.
  Stream<RemoteMessage> get foregroundMessages => _foreground.stream;

  bool get isAvailable => Firebase.apps.isNotEmpty;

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

  /// Turns push on: starts Firebase, asks for permission, registers this
  /// device's token and remembers the choice. Returns false when the server has
  /// no usable configuration or the token cannot be obtained.
  Future<bool> enable() async {
    final config = await fetchConfig();
    if (config == null || !config.usable) return false;
    if (!await _initialize(config)) return false;

    try {
      await FirebaseMessaging.instance.requestPermission();
    } catch (error) {
      debugPrint('Notification permission could not be requested: $error');
    }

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
    try {
      if (Firebase.apps.isNotEmpty) {
        // The backend registers FCM registration tokens, which the newer
        // FID-based API does not return.
        // ignore: deprecated_member_use
        await FirebaseMessaging.instance.deleteToken();
      }
    } catch (error) {
      debugPrint('Push token could not be deleted: $error');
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

  Future<bool> _initialize(PushConfig config) async {
    if (Firebase.apps.isNotEmpty) {
      _listen();
      return true;
    }
    try {
      await Firebase.initializeApp(
        options: FirebaseOptions(
          apiKey: config.apiKey,
          appId: config.appId,
          messagingSenderId: config.messagingSenderId,
          projectId: config.projectId,
        ),
      );
    } on FirebaseException catch (error) {
      if (error.code != 'duplicate-app') {
        debugPrint('Firebase could not start: ${error.message ?? error.code}');
        return false;
      }
    } catch (error) {
      debugPrint('Firebase could not start: $error');
      return false;
    }
    _listen();
    return true;
  }

  void _listen() {
    _foregroundSub ??= FirebaseMessaging.onMessage.listen(_foreground.add);
    // ignore: deprecated_member_use
    _tokenRefreshSub ??= FirebaseMessaging.instance.onTokenRefresh.listen(
      (token) => unawaited(_register(token)),
    );
  }

  Future<String?> _token() async {
    if (Firebase.apps.isEmpty) return null;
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

  Future<bool> _readEnabled() async {
    try {
      return await _storage.readPushEnabled();
    } catch (_) {
      return false;
    }
  }

  Future<void> _writeEnabled(bool value) async {
    try {
      await _storage.writePushEnabled(value);
    } catch (error) {
      debugPrint('Notification setting could not be saved: $error');
    }
  }
}

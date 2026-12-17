import 'dart:async';

import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_web_auth_2/flutter_web_auth_2.dart';

import '../config.dart';
import '../data/api/api_client.dart';
import '../data/api/api_exception.dart';
import '../data/api/server_url.dart';
import '../data/models/server_config.dart';
import '../data/storage/app_storage.dart';
import 'auth_state.dart';
import 'storage_providers.dart';

/// Opens the system browser (Android Custom Tab) for the OIDC handshake.
/// Kept behind a provider so widget tests can drive the callback without a
/// platform browser.
typedef OidcBrowserAuthenticator = Future<String> Function({
  required String url,
  required String callbackUrlScheme,
});

final oidcBrowserAuthenticatorProvider = Provider<OidcBrowserAuthenticator>(
  (ref) =>
      ({required String url, required String callbackUrlScheme}) =>
          FlutterWebAuth2.authenticate(
            url: url,
            callbackUrlScheme: callbackUrlScheme,
          ),
);

/// Owns the [_client], the persisted server URL, and the `session` cookie.
///
/// The server authenticates exclusively with an HttpOnly `session` cookie, so
/// the cookie is captured from the login response and persisted in secure
/// storage (there is no bearer token to store).
class AuthController extends Notifier<AuthState> {
  AuthController({ApiClient? apiClient}) : client = apiClient ?? ApiClient();

  final ApiClient client;

  /// Custom URL scheme registered in AndroidManifest.xml for OIDC callbacks.
  static const String oidcCallbackScheme = 'traces';
  static const String oidcCallbackHost = 'auth';

  late final AppStorage _storage;
  bool _restoreStarted = false;

  /// Background retry used when the persisted session could not be verified
  /// because the server was unreachable (offline launch).
  Timer? _reconnectTimer;
  int _reconnectAttempt = 0;

  /// Guards the one-shot transition to `needsLogin` when the session expires.
  bool _expiring = false;

  @override
  AuthState build() {
    _storage = ref.watch(appStorageProvider);
    // Central hook: any 401/403 from the API client is routed here, so a
    // mid-session expiry returns to login exactly once.
    client.onAuthExpired = _handleAuthExpired;
    ref.onDispose(() {
      _reconnectTimer?.cancel();
      client.onAuthExpired = null;
    });
    if (!_restoreStarted) {
      _restoreStarted = true;
      scheduleMicrotask(_restore);
    }
    return const AuthState(status: AuthStatus.loading);
  }

  /// OIDC entry point for the system-browser/Custom Tab flow.
  String get oidcLoginUrl {
    final base = state.serverUrl.trim().replaceFirst(RegExp(r'/+$'), '');
    return '$base/api/auth/oidc/login?mobile=1';
  }

  Future<void> _restore() async {
    final url = await _storage.readServerUrl();
    if (url == null || url.isEmpty) {
      // First run: prefill the hosted instance. Nothing is persisted until the
      // user explicitly connects, so a saved URL always wins.
      state = const AuthState(
        status: AuthStatus.needsServer,
        serverUrl: defaultServerUrl,
      );
      return;
    }

    client.baseUrl = url;
    final cookie = await _storage.readSessionCookie();
    final username = await _storage.readUsername() ?? '';
    final oidcEnabled = await _storage.readOidcEnabled();
    final demoEnabled = await _storage.readDemoEnabled();
    final demoUsername = await _storage.readDemoUsername() ?? '';
    final demoPassword = await _storage.readDemoPassword() ?? '';

    if (cookie == null || cookie.isEmpty) {
      state = AuthState(
        status: AuthStatus.needsLogin,
        serverUrl: url,
        username: username,
        oidcEnabled: oidcEnabled,
        demoEnabled: demoEnabled,
        demoUsername: demoUsername,
        demoPassword: demoPassword,
      );
      return;
    }

    client.applySession(cookie);
    try {
      await client.ensureCsrfToken();
      // Probe an authenticated endpoint; the CSRF token alone can succeed with
      // a server that no longer honours the cookie.
      await client.fetchPrivacySettings();
      state = AuthState(
        status: AuthStatus.authenticated,
        serverUrl: url,
        username: username,
        oidcEnabled: oidcEnabled,
        demoEnabled: demoEnabled,
        demoUsername: demoUsername,
        demoPassword: demoPassword,
      );
    } on ApiException catch (error) {
      if (error.isAuthFailure) {
        // The server rejected the cookie: this is a real expiry.
        await _storage.clearSessionCookie();
        client.applySession(null);
        state = AuthState(
          status: AuthStatus.needsLogin,
          serverUrl: url,
          username: username,
          oidcEnabled: oidcEnabled,
          demoEnabled: demoEnabled,
          demoUsername: demoUsername,
          demoPassword: demoPassword,
          error: 'Your session expired. Please sign in again.',
        );
        return;
      }

      // Network/timeout: keep the cookie, stay signed in, and retry in the
      // background so an offline launch does not look like a sign-out.
      state = AuthState(
        status: AuthStatus.authenticated,
        serverUrl: url,
        username: username,
        oidcEnabled: oidcEnabled,
        demoEnabled: demoEnabled,
        demoUsername: demoUsername,
        demoPassword: demoPassword,
        reconnecting: true,
      );
      _scheduleReconnect();
    }
  }

  /// Central 401/403 sink wired into [ApiClient]. Ignored unless the app is
  /// currently authenticated, so failed logins and onboarding probes do not
  /// trigger a spurious sign-out.
  void _handleAuthExpired() {
    if (!state.isAuthenticated) return;
    unawaited(_expireSession());
  }

  /// Drops the rejected session and returns to the login screen with a clear
  /// message. Used for both restore-time and mid-session expiry.
  Future<void> _expireSession() async {
    if (_expiring || !state.isAuthenticated) return;
    _expiring = true;
    _reconnectTimer?.cancel();
    final previous = state;
    state = AuthState(
      status: AuthStatus.needsLogin,
      serverUrl: previous.serverUrl,
      username: previous.username,
      oidcEnabled: previous.oidcEnabled,
      demoEnabled: previous.demoEnabled,
      demoUsername: previous.demoUsername,
      demoPassword: previous.demoPassword,
      setupRequired: previous.setupRequired,
      error: 'Your session expired. Please sign in again.',
    );
    client.applySession(null);
    try {
      await _storage.clearSessionCookie();
    } finally {
      _expiring = false;
    }
  }

  void _scheduleReconnect() {
    _reconnectTimer?.cancel();
    _reconnectAttempt = 0;
    _armReconnect();
  }

  void _armReconnect() {
    _reconnectTimer?.cancel();
    final seconds = _reconnectAttempt == 0
        ? 3
        : (_reconnectAttempt >= 9 ? 30 : 3 + _reconnectAttempt * 3);
    _reconnectTimer = Timer(Duration(seconds: seconds), _attemptReconnect);
  }

  Future<void> _attemptReconnect() async {
    if (!state.isAuthenticated || !state.reconnecting) return;
    try {
      await client.ensureCsrfToken();
      await client.fetchPrivacySettings();
      if (!state.isAuthenticated) return;
      _reconnectAttempt = 0;
      state = state.copyWith(reconnecting: false, clearError: true);
    } on ApiException catch (error) {
      if (error.isAuthFailure) {
        await _expireSession();
        return;
      }
      _reconnectAttempt++;
      _armReconnect();
    }
  }

  /// Validates and persists a new server address, then probes `/api/config`
  /// and `/api/check-setup`.
  Future<void> connectToServer(String input) async {
    final normalized = normalizeServerUrl(input);
    if (!isValidServerUrl(normalized)) {
      state = state.copyWith(
        status: AuthStatus.needsServer,
        error: 'Enter a valid server address, e.g. https://traces.example.com',
      );
      return;
    }

    state = AuthState(
      status: AuthStatus.loading,
      serverUrl: normalized,
      connecting: true,
    );
    client.baseUrl = normalized;

    try {
      final config = ServerConfig.fromJson(await client.fetchServerConfig());
      final setupRequired = await client.checkSetup();
      await _storage.writeServerUrl(normalized);
      await _storage.writeOidcEnabled(config.oidcEnabled);
      await _storage.writeDemoConfig(
        enabled: config.demoEnabled,
        username: config.demoUsername,
        password: config.demoPassword,
      );
      state = AuthState(
        status: AuthStatus.needsLogin,
        serverUrl: normalized,
        oidcEnabled: config.oidcEnabled,
        demoEnabled: config.demoEnabled,
        demoUsername: config.demoUsername,
        demoPassword: config.demoPassword,
        setupRequired: setupRequired,
      );
    } on ApiException catch (error) {
      state = AuthState(
        status: AuthStatus.needsServer,
        serverUrl: normalized,
        error: 'Could not reach $normalized — ${error.message}',
      );
    }
  }

  Future<void> forgetServer() async {
    _reconnectTimer?.cancel();
    client.applySession(null);
    await _storage.clearSessionCookie();
    state = const AuthState(
      status: AuthStatus.needsServer,
      serverUrl: defaultServerUrl,
    );
  }

  /// Username/password login (also performs first-run admin creation when the
  /// server reports no users yet).
  Future<bool> signIn({required String username, required String password}) async {
    final trimmed = username.trim();
    if (trimmed.isEmpty || password.isEmpty) {
      state = state.copyWith(
        status: AuthStatus.needsLogin,
        error: 'Enter your username and password',
      );
      return false;
    }

    state = state.copyWith(status: AuthStatus.loading, clearError: true);
    try {
      final outcome = await client.login(
        username: trimmed,
        password: password,
        setup: state.setupRequired,
      );
      final cookie = outcome.sessionCookie ?? client.sessionCookie;
      if (cookie == null || cookie.isEmpty) {
        state = state.copyWith(
          status: AuthStatus.needsLogin,
          error: 'The server did not return a session. Please try again.',
        );
        return false;
      }

      _reconnectTimer?.cancel();
      _reconnectAttempt = 0;
      await _storage.writeSessionCookie(cookie);
      await _storage.writeUsername(trimmed);
      state = state.copyWith(
        status: AuthStatus.authenticated,
        username: trimmed,
        setupRequired: false,
        reconnecting: false,
        clearError: true,
      );
      return true;
    } on ApiException catch (error) {
      state = state.copyWith(status: AuthStatus.needsLogin, error: error.message);
      return false;
    }
  }

  /// Starts the OIDC login in the system browser (Custom Tab), handles the
  /// `traces://auth` callback, exchanges the one-time code for a normal
  /// `session` cookie, and completes sign-in through [completeOidcSignIn].
  Future<bool> signInWithOidc() async {
    if (state.serverUrl.trim().isEmpty) {
      state = state.copyWith(
        status: AuthStatus.needsLogin,
        error: 'No server configured. Connect to a server first.',
      );
      return false;
    }
    state = state.copyWith(status: AuthStatus.loading, clearError: true);
    try {
      final authenticate = ref.read(oidcBrowserAuthenticatorProvider);
      final result = await authenticate(
        url: oidcLoginUrl,
        callbackUrlScheme: oidcCallbackScheme,
      );
      final callback = Uri.parse(result);
      if (callback.scheme != oidcCallbackScheme ||
          callback.host != oidcCallbackHost) {
        state = state.copyWith(
          status: AuthStatus.needsLogin,
          error: 'SSO sign-in returned an unexpected response.',
        );
        return false;
      }
      final oidcError = callback.queryParameters['error'];
      if (oidcError != null && oidcError.isNotEmpty) {
        state = state.copyWith(
          status: AuthStatus.needsLogin,
          error: _oidcErrorMessage(oidcError),
        );
        return false;
      }
      final code = callback.queryParameters['code'];
      if (code == null || code.isEmpty) {
        state = state.copyWith(
          status: AuthStatus.needsLogin,
          error: 'SSO sign-in did not return a code.',
        );
        return false;
      }
      final session = await client.exchangeMobileCode(code);
      if (session == null || session.isEmpty) {
        state = state.copyWith(
          status: AuthStatus.needsLogin,
          error: 'The server did not return a session. Please try again.',
        );
        return false;
      }
      await completeOidcSignIn(session);
      return state.isAuthenticated;
    } on PlatformException catch (error) {
      final cancelled =
          error.code == 'CANCELED' || error.code.toLowerCase() == 'canceled';
      state = state.copyWith(
        status: AuthStatus.needsLogin,
        error: cancelled
            ? 'SSO sign-in was cancelled.'
            : 'SSO sign-in could not be completed. Please try again.',
      );
      return false;
    } on ApiException catch (error) {
      state = state.copyWith(
        status: AuthStatus.needsLogin,
        error: error.message,
      );
      return false;
    } on FormatException {
      state = state.copyWith(
        status: AuthStatus.needsLogin,
        error: 'SSO sign-in returned an unexpected response.',
      );
      return false;
    } on Object {
      state = state.copyWith(
        status: AuthStatus.needsLogin,
        error: 'SSO sign-in failed. Please try again.',
      );
      return false;
    }
  }

  String _oidcErrorMessage(String message) {
    switch (message) {
      case 'access_denied':
      case 'canceled':
      case 'CANCELED':
        return 'SSO sign-in was cancelled.';
      case 'oidc_expired':
        return 'SSO sign-in expired. Please try again.';
      default:
        return 'SSO sign-in failed: $message';
    }
  }

  /// Completes sign-in with a `session` cookie returned by the mobile OIDC
  /// exchange. The cookie is persisted before the CSRF handshake so a transient
  /// failure does not throw away a valid session; the error is surfaced and the
  /// user can retry (or relaunch, where restore probes it again).
  Future<void> completeOidcSignIn(String sessionCookie) async {
    client.applySession(sessionCookie);
    await _storage.writeSessionCookie(sessionCookie);
    try {
      await client.ensureCsrfToken();
      _reconnectTimer?.cancel();
      _reconnectAttempt = 0;
      state = state.copyWith(
        status: AuthStatus.authenticated,
        reconnecting: false,
        clearError: true,
      );
    } on ApiException catch (error) {
      state = state.copyWith(
        status: AuthStatus.needsLogin,
        error: error.isAuthFailure
            ? 'Your session expired while signing in. Please try again.'
            : 'Signed in, but the session could not be verified '
                '(${error.message}). Check your connection and try again.',
      );
    }
  }

  /// Signs in with the demo credentials advertised by the server for app
  /// review. Kept separate from the form so the password never reaches the UI.
  Future<bool> signInWithDemo() async {
    if (!state.hasDemoCredentials) {
      state = state.copyWith(
        status: AuthStatus.needsLogin,
        error: 'Demo sign-in is not available on this server.',
      );
      return false;
    }
    return signIn(username: state.demoUsername, password: state.demoPassword);
  }

  Future<void> signOut() async {
    _reconnectTimer?.cancel();
    final previous = state;
    state = state.copyWith(status: AuthStatus.loading, clearError: true);
    await client.logout();
    await _storage.clearSessionCookie();
    state = AuthState(
      status: AuthStatus.needsLogin,
      serverUrl: previous.serverUrl,
      username: previous.username,
      oidcEnabled: previous.oidcEnabled,
      demoEnabled: previous.demoEnabled,
      demoUsername: previous.demoUsername,
      demoPassword: previous.demoPassword,
    );
  }

  /// Leaves the authenticated UI after `DELETE /api/me` succeeded. The server
  /// already destroyed the session, so calling `/api/logout` would just fail;
  /// only the local cookie is dropped.
  Future<void> signOutAfterDeletion() async {
    _reconnectTimer?.cancel();
    final previous = state;
    client.applySession(null);
    await _storage.clearSessionCookie();
    state = AuthState(
      status: AuthStatus.needsLogin,
      serverUrl: previous.serverUrl,
      username: previous.username,
      oidcEnabled: previous.oidcEnabled,
      demoEnabled: previous.demoEnabled,
      demoUsername: previous.demoUsername,
      demoPassword: previous.demoPassword,
      setupRequired: previous.setupRequired,
    );
  }
}

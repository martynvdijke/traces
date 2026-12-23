import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../state/providers.dart';
import 'push_service.dart';

/// The push service shares the app's [ApiClient] and storage, so the session
/// cookie and the user's notification choice are always the live ones.
final pushServiceProvider = Provider<PushService>((ref) {
  final service = PushService(
    ref.watch(apiClientProvider),
    ref.watch(appStorageProvider),
  );
  ref.onDispose(service.dispose);
  return service;
});

/// What the settings screen may offer: whether the server sent a complete
/// Firebase configuration and whether this device is registered.
class NotificationState {
  const NotificationState({
    this.available = false,
    this.enabled = false,
    this.busy = false,
    this.error = '',
  });

  /// The server has push switched on and supplied every Firebase option.
  final bool available;
  final bool enabled;

  /// A change is being applied.
  final bool busy;
  final String error;

  NotificationState copyWith({
    bool? available,
    bool? enabled,
    bool? busy,
    String? error,
  }) {
    return NotificationState(
      available: available ?? this.available,
      enabled: enabled ?? this.enabled,
      busy: busy ?? this.busy,
      error: error ?? this.error,
    );
  }
}

/// Keeps the device's registration in step with the signed-in session.
///
/// It is instantiated by the app root, so push is prepared as soon as the user
/// is authenticated and silently does nothing on servers without push.
final notificationControllerProvider =
    NotifierProvider<NotificationController, NotificationState>(
      NotificationController.new,
    );

class NotificationController extends Notifier<NotificationState> {
  @override
  NotificationState build() {
    // A different server (or a signed-out user) has different credentials, so
    // the previous availability no longer applies.
    final auth = ref.watch(authControllerProvider);
    if (auth.status != AuthStatus.authenticated) {
      return const NotificationState();
    }
    scheduleMicrotask(refresh);
    return const NotificationState();
  }

  PushService get _service => ref.read(pushServiceProvider);

  /// Asks the server whether push is configured, prepares the device from the
  /// persisted tri-state choice, and reads the resulting state.
  Future<void> refresh() async {
    await _service.ensureEnabled();
    final config = await _service.fetchConfig();
    final available = config?.usable ?? false;
    final enabled = available && await _service.isEnabled(config: config);
    if (!ref.mounted) return;
    state = NotificationState(available: available, enabled: enabled);
  }

  Future<void> setEnabled(bool value) async {
    if (state.busy || !state.available) return;
    state = state.copyWith(busy: true, error: '');
    if (value) {
      final started = await _service.enable();
      if (!ref.mounted) return;
      if (!started) {
        state = state.copyWith(
          busy: false,
          enabled: false,
          error: 'Notifications could not be turned on. Try again later.',
        );
        return;
      }
      state = state.copyWith(busy: false, enabled: true);
      return;
    }
    await _service.disable();
    if (!ref.mounted) return;
    state = state.copyWith(busy: false, enabled: false);
  }

  /// Removes this device's registration while keeping the user's choice, so
  /// the next sign-in registers again. Called from every sign-out path.
  Future<void> unregisterForSignOut() => _service.unregisterForSignOut();
}

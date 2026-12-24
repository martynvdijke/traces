import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/api/api_exception.dart';
import '../../data/api/device_pairing.dart';
import '../../state/providers.dart';
import '../../widgets/traces_logo.dart';

/// Username/password sign-in, first-run admin creation, and SSO / device-code
/// entry points.
class LoginScreen extends ConsumerStatefulWidget {
  const LoginScreen({super.key});

  @override
  ConsumerState<LoginScreen> createState() => _LoginScreenState();
}

class _LoginScreenState extends ConsumerState<LoginScreen> {
  late final TextEditingController _username;
  late final TextEditingController _password;
  bool _obscure = true;

  // Device pairing (6-character code) state.
  bool _pairingOpen = false;
  bool _pairingStarting = false;
  bool _pairingPolling = false;
  DevicePairingStart? _pairingStart;
  String? _pairingError;
  String? _pairingStatus;
  int _pairingGeneration = 0;
  Timer? _pollTimer;
  Duration _pollDelay = const Duration(seconds: 2);
  DateTime? _pairingDeadline;
  int _backoffSeconds = 2;

  @override
  void initState() {
    super.initState();
    _username = TextEditingController(
      text: ref.read(authControllerProvider).username,
    );
    _password = TextEditingController();
  }

  @override
  void dispose() {
    _pollTimer?.cancel();
    _pairingGeneration++;
    _username.dispose();
    _password.dispose();
    super.dispose();
  }

  Future<void> _signIn() async {
    FocusScope.of(context).unfocus();
    await ref
        .read(authControllerProvider.notifier)
        .signIn(username: _username.text, password: _password.text);
  }

  Future<void> _signInWithOidc() async {
    FocusScope.of(context).unfocus();
    await ref.read(authControllerProvider.notifier).signInWithOidc();
  }

  Future<void> _signInWithDemo() async {
    FocusScope.of(context).unfocus();
    await ref.read(authControllerProvider.notifier).signInWithDemo();
  }

  Future<void> _startDevicePairing() async {
    FocusScope.of(context).unfocus();
    final auth = ref.read(authControllerProvider);
    final generation = ++_pairingGeneration;
    _pollTimer?.cancel();
    _pollTimer = null;
    setState(() {
      _pairingOpen = true;
      _pairingStarting = true;
      _pairingPolling = false;
      _pairingStart = null;
      _pairingError = null;
      _pairingStatus = null;
    });

    try {
      final start = await ref
          .read(devicePairingClientProvider)
          .start(auth.serverUrl, deviceName: 'TRACES Android');
      if (!mounted || generation != _pairingGeneration || !_pairingOpen) {
        return;
      }
      final interval = start.interval < 1 ? 1 : start.interval;
      setState(() {
        _pairingStarting = false;
        _pairingPolling = true;
        _pairingStart = start;
        _pairingDeadline = DateTime.now().add(
          Duration(seconds: start.expiresIn),
        );
        _pollDelay = Duration(seconds: interval);
        _backoffSeconds = 2;
      });
      _scheduleNextPoll(generation);
    } on ApiException catch (error) {
      if (!mounted || generation != _pairingGeneration) return;
      setState(() {
        _pairingStarting = false;
        _pairingError = error.message;
      });
    } on FormatException {
      if (!mounted || generation != _pairingGeneration) return;
      setState(() {
        _pairingStarting = false;
        _pairingError = 'The server returned an unexpected pairing response.';
      });
    } on Object {
      if (!mounted || generation != _pairingGeneration) return;
      setState(() {
        _pairingStarting = false;
        _pairingError = 'Could not start device sign-in. Try again.';
      });
    }
  }

  void _scheduleNextPoll(int generation) {
    if (!mounted || generation != _pairingGeneration) return;
    _pollTimer?.cancel();
    _pollTimer = Timer(_pollDelay, () => _pollPairing(generation));
  }

  Future<void> _pollPairing(int generation) async {
    final start = _pairingStart;
    final deadline = _pairingDeadline;
    if (!mounted ||
        generation != _pairingGeneration ||
        start == null ||
        deadline == null) {
      return;
    }
    if (!DateTime.now().isBefore(deadline)) {
      _failPairing(generation, 'The sign-in code expired. Start again.');
      return;
    }

    final baseSeconds = start.interval < 1 ? 1 : start.interval;
    try {
      final result = await ref
          .read(devicePairingClientProvider)
          .poll(ref.read(authControllerProvider).serverUrl, start.deviceCode);
      if (!mounted || generation != _pairingGeneration) return;
      switch (result.status) {
        case DevicePairingPollStatus.approved:
          final token = result.token;
          if (token == null || token.isEmpty) {
            _failPairing(
              generation,
              'The server did not return a session. Please try again.',
            );
            return;
          }
          _pollTimer?.cancel();
          _pollTimer = null;
          setState(() {
            _pairingPolling = false;
            _pairingStatus = 'Approved — signing you in…';
            _pairingError = null;
          });
          await ref
              .read(authControllerProvider.notifier)
              .completeOidcSignIn(token);
          if (!mounted || generation != _pairingGeneration) return;
          final auth = ref.read(authControllerProvider);
          if (auth.isAuthenticated) {
            setState(() {
              _pairingOpen = false;
              _pairingStart = null;
              _pairingStatus = null;
              _pairingError = null;
            });
          } else {
            setState(() {
              _pairingStatus = null;
              _pairingError =
                  auth.error ??
                  'Signed in, but the session could not be verified.';
            });
          }
          return;
        case DevicePairingPollStatus.pending:
          _pollDelay = Duration(seconds: baseSeconds);
          _backoffSeconds = 2;
          break;
        case DevicePairingPollStatus.slowDown:
          _pollDelay = Duration(seconds: baseSeconds + 5);
          _backoffSeconds = 2;
          break;
        case DevicePairingPollStatus.accessDenied:
          _failPairing(
            generation,
            'Sign-in was denied on the approving device.',
          );
          return;
        case DevicePairingPollStatus.expiredToken:
          _failPairing(generation, 'The sign-in code expired. Start again.');
          return;
        case DevicePairingPollStatus.invalidGrant:
          _failPairing(
            generation,
            'This sign-in request is no longer valid. Start again.',
          );
          return;
      }
      if (!mounted || generation != _pairingGeneration) return;
      _scheduleNextPoll(generation);
    } on ApiException catch (error) {
      if (!mounted || generation != _pairingGeneration) return;
      final status = error.statusCode;
      if (status == null || status >= 500) {
        // Transient network/server failure: retry with exponential backoff.
        _pollDelay = Duration(seconds: _backoffSeconds);
        _backoffSeconds = _backoffSeconds >= 30 ? 30 : _backoffSeconds * 2;
        _scheduleNextPoll(generation);
      } else {
        _failPairing(generation, error.message);
      }
    } on Object {
      if (!mounted || generation != _pairingGeneration) return;
      _pollDelay = Duration(seconds: _backoffSeconds);
      _backoffSeconds = _backoffSeconds >= 30 ? 30 : _backoffSeconds * 2;
      _scheduleNextPoll(generation);
    }
  }

  void _failPairing(int generation, String message) {
    if (!mounted || generation != _pairingGeneration) return;
    _pollTimer?.cancel();
    _pollTimer = null;
    setState(() {
      _pairingPolling = false;
      _pairingStatus = null;
      _pairingError = message;
    });
  }

  void _cancelPairing() {
    _pairingGeneration++;
    _pollTimer?.cancel();
    _pollTimer = null;
    if (!mounted) return;
    setState(() {
      _pairingOpen = false;
      _pairingStarting = false;
      _pairingPolling = false;
      _pairingStart = null;
      _pairingError = null;
      _pairingStatus = null;
    });
  }

  Future<void> _openPairingBrowser() async {
    final start = _pairingStart;
    if (start == null) return;
    final target = start.verificationUriComplete.isNotEmpty
        ? start.verificationUriComplete
        : start.verificationUri;
    final uri = Uri.tryParse(target);
    if (uri == null) {
      setState(() => _pairingError = 'The verification address is invalid.');
      return;
    }
    try {
      final opened = await ref.read(pairingBrowserOpenerProvider)(uri);
      if (!mounted) return;
      if (!opened) {
        setState(() {
          _pairingError = 'Could not open a browser. Copy the code and open the address manually.';
        });
      }
    } on Object {
      if (!mounted) return;
      setState(() {
        _pairingError = 'Could not open a browser. Copy the code and open the address manually.';
      });
    }
  }

  Future<void> _copyPairingCode() async {
    final start = _pairingStart;
    if (start == null) return;
    await Clipboard.setData(ClipboardData(text: start.userCode));
    if (!mounted) return;
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(const SnackBar(content: Text('Code copied')));
  }

  Widget _buildPairingCard(BuildContext context, AuthState auth) {
    final scheme = Theme.of(context).colorScheme;
    final start = _pairingStart;
    return Card(
      key: const Key('pairing-card'),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(
              'Sign in with code',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            if (_pairingStarting)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 16),
                child: Center(child: CircularProgressIndicator()),
              )
            else if (start != null) ...[
              Text(
                'On a signed-in phone or computer, open '
                '${start.verificationUri} and enter this code.',
                style: Theme.of(context).textTheme.bodySmall,
              ),
              const SizedBox(height: 12),
              Container(
                padding: const EdgeInsets.symmetric(vertical: 12),
                decoration: BoxDecoration(
                  color: scheme.surfaceContainerHighest,
                  borderRadius: BorderRadius.circular(10),
                ),
                child: Text(
                  start.displayCode,
                  key: const Key('pairing-code'),
                  textAlign: TextAlign.center,
                  style: Theme.of(context).textTheme.headlineMedium?.copyWith(
                    fontFamily: 'monospace',
                    fontWeight: FontWeight.bold,
                    letterSpacing: 4,
                  ),
                ),
              ),
              const SizedBox(height: 12),
              OutlinedButton.icon(
                key: const Key('pairing-open-browser'),
                onPressed: _openPairingBrowser,
                icon: const Icon(Icons.open_in_browser),
                label: const Text('Open browser'),
              ),
              const SizedBox(height: 8),
              OutlinedButton.icon(
                key: const Key('pairing-copy-code'),
                onPressed: _copyPairingCode,
                icon: const Icon(Icons.copy),
                label: const Text('Copy code'),
              ),
              if (_pairingPolling || _pairingStatus != null) ...[
                const SizedBox(height: 12),
                Row(
                  mainAxisAlignment: MainAxisAlignment.center,
                  children: [
                    if (_pairingPolling) ...[
                      const SizedBox(
                        width: 14,
                        height: 14,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      ),
                      const SizedBox(width: 8),
                    ],
                    Flexible(
                      child: Text(
                        _pairingStatus ?? 'Waiting for approval…',
                        style: Theme.of(context).textTheme.bodySmall,
                      ),
                    ),
                  ],
                ),
              ],
            ],
            if (_pairingError != null) ...[
              const SizedBox(height: 8),
              Text(_pairingError!, style: TextStyle(color: scheme.error)),
            ],
            const SizedBox(height: 12),
            TextButton(
              key: const Key('pairing-cancel'),
              onPressed: _cancelPairing,
              child: Text(
                start == null && !_pairingStarting ? 'Close' : 'Cancel',
              ),
            ),
          ],
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final auth = ref.watch(authControllerProvider);
    final scheme = Theme.of(context).colorScheme;
    final isSetup = auth.setupRequired;

    return Scaffold(
      appBar: AppBar(
        title: Text(isSetup ? 'Create admin account' : 'Sign in'),
        actions: [
          IconButton(
            tooltip: 'Change server',
            icon: const Icon(Icons.dns_outlined),
            onPressed: auth.isBusy
                ? null
                : () =>
                      ref.read(authControllerProvider.notifier).forgetServer(),
          ),
        ],
      ),
      body: SafeArea(
        child: Center(
          child: SingleChildScrollView(
            padding: const EdgeInsets.all(24),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 420),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  const Center(child: TracesLogo(size: 80)),
                  const SizedBox(height: 24),
                  if (isSetup)
                    Card(
                      child: Padding(
                        padding: const EdgeInsets.all(12),
                        child: Text(
                          'This server has no users yet. Enter a username and '
                          'password (min. 8 characters) to create the admin account.',
                          style: Theme.of(context).textTheme.bodySmall,
                        ),
                      ),
                    ),
                  if (isSetup) const SizedBox(height: 16),
                  TextField(
                    key: const Key('login-username'),
                    controller: _username,
                    autocorrect: false,
                    enableSuggestions: false,
                    autofillHints: const [AutofillHints.username],
                    textInputAction: TextInputAction.next,
                    decoration: const InputDecoration(
                      labelText: 'Username',
                      prefixIcon: Icon(Icons.person_outline),
                    ),
                  ),
                  const SizedBox(height: 12),
                  TextField(
                    key: const Key('login-password'),
                    controller: _password,
                    obscureText: _obscure,
                    onSubmitted: (_) => _signIn(),
                    decoration: InputDecoration(
                      labelText: 'Password',
                      prefixIcon: const Icon(Icons.lock_outline),
                      suffixIcon: IconButton(
                        icon: Icon(
                          _obscure ? Icons.visibility_off : Icons.visibility,
                        ),
                        onPressed: () => setState(() => _obscure = !_obscure),
                      ),
                    ),
                  ),
                  if (auth.hasError) ...[
                    const SizedBox(height: 12),
                    Text(auth.error!, style: TextStyle(color: scheme.error)),
                  ],
                  const SizedBox(height: 20),
                  FilledButton.icon(
                    key: const Key('login-submit'),
                    onPressed: auth.isBusy ? null : _signIn,
                    icon: auth.isBusy
                        ? const SizedBox(
                            width: 18,
                            height: 18,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const Icon(Icons.login),
                    label: Text(
                      isSetup
                          ? 'Create account & sign in'
                          : (auth.isBusy ? 'Signing in…' : 'Sign in'),
                    ),
                  ),
                  if (auth.demoEnabled) ...[
                    const SizedBox(height: 8),
                    TextButton.icon(
                      key: const Key('login-demo'),
                      onPressed: auth.isBusy ? null : _signInWithDemo,
                      icon: const Icon(Icons.play_circle_outline),
                      label: const Text('Try the demo account'),
                    ),
                    Text(
                      'Explore the shared demo server with sample memories.',
                      textAlign: TextAlign.center,
                      style: Theme.of(context).textTheme.bodySmall
                          ?.copyWith(color: scheme.outline),
                    ),
                  ],
                  if (auth.oidcEnabled) ...[
                    const SizedBox(height: 12),
                    OutlinedButton.icon(
                      key: const Key('login-oidc'),
                      onPressed: auth.isBusy ? null : _signInWithOidc,
                      icon: const Icon(Icons.account_circle_outlined),
                      label: const Text('Sign in with SSO'),
                    ),
                  ],
                  if (!isSetup) ...[
                    const SizedBox(height: 12),
                    if (!_pairingOpen)
                      OutlinedButton.icon(
                        key: const Key('login-device-code'),
                        onPressed: auth.isBusy || _pairingStarting
                            ? null
                            : _startDevicePairing,
                        icon: const Icon(Icons.qr_code_2),
                        label: const Text('Sign in with code'),
                      )
                    else
                      _buildPairingCard(context, auth),
                  ],
                  const SizedBox(height: 24),
                  Text(
                    auth.serverUrl,
                    textAlign: TextAlign.center,
                    style: Theme.of(context).textTheme.bodySmall
                        ?.copyWith(color: scheme.outline),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}

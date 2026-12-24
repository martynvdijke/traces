import 'package:dio/dio.dart';

import 'api_exception.dart';

/// The requested device-pairing parameters returned by
/// `POST /auth/device/start`.
class DevicePairingStart {
  const DevicePairingStart({
    required this.deviceCode,
    required this.userCode,
    required this.verificationUri,
    required this.verificationUriComplete,
    required this.expiresIn,
    required this.interval,
  });

  final String deviceCode;
  final String userCode;
  final String verificationUri;
  final String verificationUriComplete;
  final int expiresIn;
  final int interval;

  /// Displays the 6-character code grouped for readability (`K7M-4QX`).
  String get displayCode => userCode.length == 6
      ? '${userCode.substring(0, 3)}-${userCode.substring(3)}'
      : userCode;

  static const String _alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';

  factory DevicePairingStart.fromJson(Map<String, dynamic> json) {
    final deviceCode = json['device_code'];
    final userCode = json['user_code'];
    final verificationUri = json['verification_uri'];
    if (deviceCode is! String || deviceCode.trim().isEmpty) {
      throw const FormatException('Missing device_code');
    }
    if (userCode is! String ||
        userCode.length != 6 ||
        !userCode.split('').every(_alphabet.contains)) {
      throw const FormatException('Invalid user_code');
    }
    if (verificationUri is! String || Uri.tryParse(verificationUri) == null) {
      throw const FormatException('Invalid verification_uri');
    }
    final complete = json['verification_uri_complete'];
    final expiresIn = _positiveInt(json['expires_in'], 600);
    final interval = _positiveInt(json['interval'], 2);
    return DevicePairingStart(
      deviceCode: deviceCode.trim(),
      userCode: userCode,
      verificationUri: verificationUri,
      verificationUriComplete: complete is String && complete.trim().isNotEmpty
          ? complete.trim()
          : '$verificationUri?code=${Uri.encodeQueryComponent(userCode)}',
      expiresIn: expiresIn,
      interval: interval,
    );
  }

  static int _positiveInt(dynamic value, int fallback) {
    if (value is num && value > 0) return value.toInt();
    return fallback;
  }
}

/// Account summary returned once a pairing request is approved.
class DevicePairingUser {
  const DevicePairingUser({
    required this.id,
    required this.name,
    required this.username,
    required this.email,
    required this.role,
  });

  final int id;
  final String name;
  final String username;
  final String email;
  final String role;

  factory DevicePairingUser.fromJson(Map<String, dynamic> json) {
    final id = json['id'];
    return DevicePairingUser(
      id: id is num ? id.toInt() : int.tryParse('$id') ?? 0,
      name: '${json['name'] ?? ''}',
      username: '${json['username'] ?? ''}',
      email: '${json['email'] ?? ''}',
      role: '${json['role'] ?? 'user'}',
    );
  }
}

enum DevicePairingPollStatus {
  approved,
  pending,
  slowDown,
  accessDenied,
  expiredToken,
  invalidGrant,
}

/// Result of one `POST /auth/device/poll` request.
class DevicePairingPollResult {
  const DevicePairingPollResult({
    required this.status,
    this.token,
    this.user,
    this.csrf,
    this.cookieName,
    this.expiresIn,
  });

  final DevicePairingPollStatus status;
  final String? token;
  final DevicePairingUser? user;
  final String? csrf;
  final String? cookieName;
  final int? expiresIn;

  bool get isApproved => status == DevicePairingPollStatus.approved;
}

/// Public client for the Device Pairing v1 endpoints. It never sends the
/// stored app session cookie or CSRF header: both endpoints are public and
/// cookie-less.
class DevicePairingClient {
  DevicePairingClient({Dio? dio}) : _dio = dio ?? Dio() {
    _dio.options
      ..connectTimeout = const Duration(seconds: 15)
      ..receiveTimeout = const Duration(seconds: 30)
      ..sendTimeout = const Duration(seconds: 15)
      ..responseType = ResponseType.json
      ..headers['Accept'] = 'application/json';
  }

  final Dio _dio;

  String _base(String serverUrl) =>
      serverUrl.trim().replaceFirst(RegExp(r'/+$'), '');

  Map<String, dynamic> _unwrap(dynamic data) {
    if (data is Map) {
      final map = Map<String, dynamic>.from(data);
      final nested = map['data'];
      if (nested is Map && nested.isNotEmpty) {
        return Map<String, dynamic>.from(nested);
      }
      return map;
    }
    throw const FormatException('Unexpected server response');
  }

  /// Starts a pairing request on [serverUrl].
  Future<DevicePairingStart> start(
    String serverUrl, {
    String? deviceName,
  }) async {
    try {
      final response = await _dio.post<dynamic>(
        '${_base(serverUrl)}/auth/device/start',
        data: <String, dynamic>{
          if (deviceName != null && deviceName.trim().isNotEmpty)
            'device_name': deviceName.trim(),
        },
      );
      return DevicePairingStart.fromJson(_unwrap(response.data));
    } on DioException catch (error) {
      throw ApiException.fromDio(error);
    }
  }

  /// Polls a pending pairing request. OAuth-style pending/error states are
  /// returned as typed results; transport errors throw [ApiException].
  Future<DevicePairingPollResult> poll(
    String serverUrl,
    String deviceCode,
  ) async {
    try {
      final response = await _dio.post<dynamic>(
        '${_base(serverUrl)}/auth/device/poll',
        data: <String, dynamic>{'device_code': deviceCode},
      );
      final data = _unwrap(response.data);
      final tokenValue = data['session'] ?? data['token'];
      final token = tokenValue is String ? tokenValue.trim() : '';
      if (token.isEmpty) {
        throw const ApiException('The server did not return a session.');
      }
      final userValue = data['user'];
      final user = userValue is Map
          ? DevicePairingUser.fromJson(Map<String, dynamic>.from(userValue))
          : null;
      final expires = data['expires_in'];
      return DevicePairingPollResult(
        status: DevicePairingPollStatus.approved,
        token: token,
        user: user,
        csrf: data['csrf'] is String ? data['csrf'] as String : null,
        cookieName: data['cookie_name'] is String
            ? data['cookie_name'] as String
            : null,
        expiresIn: expires is num ? expires.toInt() : null,
      );
    } on DioException catch (error) {
      final response = error.response;
      final data = response?.data;
      if (response?.statusCode == 429) {
        return const DevicePairingPollResult(
          status: DevicePairingPollStatus.slowDown,
        );
      }
      if (data is Map && data['error'] is String) {
        switch (data['error']) {
          case 'authorization_pending':
            return const DevicePairingPollResult(
              status: DevicePairingPollStatus.pending,
            );
          case 'slow_down':
            return const DevicePairingPollResult(
              status: DevicePairingPollStatus.slowDown,
            );
          case 'access_denied':
            return const DevicePairingPollResult(
              status: DevicePairingPollStatus.accessDenied,
            );
          case 'expired_token':
            return const DevicePairingPollResult(
              status: DevicePairingPollStatus.expiredToken,
            );
          case 'invalid_grant':
            return const DevicePairingPollResult(
              status: DevicePairingPollStatus.invalidGrant,
            );
        }
      }
      throw ApiException.fromDio(error);
    }
  }
}

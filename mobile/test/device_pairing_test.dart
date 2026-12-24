import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/api/api_exception.dart';
import 'package:traces/src/data/api/device_pairing.dart';

class _Response {
  _Response(this.status, this.body);
  final int status;
  final String body;
}

class _RecordingAdapter implements HttpClientAdapter {
  _RecordingAdapter(this.responses);

  final List<_Response> responses;
  final List<RequestOptions> requests = [];
  int _index = 0;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    final response = responses[_index++];
    return ResponseBody.fromString(
      response.body,
      response.status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

DevicePairingClient _client(List<_Response> responses) {
  final dio = Dio()..httpClientAdapter = _RecordingAdapter(responses);
  return DevicePairingClient(dio: dio);
}

void main() {
  const startJson = {
    'device_code': 'device-code-43-chars',
    'user_code': 'K7M4QX',
    'verification_uri': 'https://traces.test/auth/device',
    'verification_uri_complete': 'https://traces.test/auth/device?code=K7M4QX',
    'expires_in': 600,
    'interval': 2,
  };

  const approvedJson = {
    'session': 'session-token-abc',
    'token': 'session-token-abc',
    'token_type': 'Cookie',
    'cookie_name': 'session',
    'csrf': 'csrf-token',
    'expires_in': 7776000,
    'user': {
      'id': 7,
      'name': 'Alex Family',
      'username': 'alex',
      'email': 'alex@example.com',
      'role': 'user',
    },
  };

  test('start parses fields and posts to /auth/device/start', () async {
    final client = _client([_Response(200, jsonEncode(startJson))]);
    final start = await client.start(
      'https://traces.test/',
      deviceName: 'Living Room TV',
    );
    expect(start.deviceCode, 'device-code-43-chars');
    expect(start.userCode, 'K7M4QX');
    expect(start.displayCode, 'K7M-4QX');
    expect(start.verificationUri, 'https://traces.test/auth/device');
    expect(
      start.verificationUriComplete,
      'https://traces.test/auth/device?code=K7M4QX',
    );
    expect(start.expiresIn, 600);
    expect(start.interval, 2);
  });

  test('start parses wrapped data and validates fields', () async {
    final wrapped = _client([
      _Response(200, jsonEncode({'data': startJson})),
    ]);
    final start = await wrapped.start('https://traces.test');
    expect(start.userCode, 'K7M4QX');

    final invalid = _client([
      _Response(200, jsonEncode({'device_code': 'x', 'user_code': 'A0B1C2'})),
    ]);
    await expectLater(
      invalid.start('https://traces.test'),
      throwsA(isA<FormatException>()),
    );
  });

  test('poll returns approved token and user', () async {
    final client = _client([_Response(200, jsonEncode(approvedJson))]);
    final result = await client.poll('https://traces.test', 'device-code');
    expect(result.status, DevicePairingPollStatus.approved);
    expect(result.token, 'session-token-abc');
    expect(result.csrf, 'csrf-token');
    expect(result.cookieName, 'session');
    expect(result.expiresIn, 7776000);
    expect(result.user?.username, 'alex');
    expect(result.user?.name, 'Alex Family');
    expect(result.user?.role, 'user');
  });

  test('poll maps OAuth-style error states', () async {
    const cases = {
      'authorization_pending': DevicePairingPollStatus.pending,
      'slow_down': DevicePairingPollStatus.slowDown,
      'access_denied': DevicePairingPollStatus.accessDenied,
      'expired_token': DevicePairingPollStatus.expiredToken,
      'invalid_grant': DevicePairingPollStatus.invalidGrant,
    };
    for (final entry in cases.entries) {
      final client = _client([
        _Response(400, jsonEncode({'error': entry.key})),
      ]);
      final result = await client.poll('https://traces.test', 'device-code');
      expect(result.status, entry.value, reason: entry.key);
    }
  });

  test('poll maps rate limiting to slow down', () async {
    final client = _client([_Response(429, '{"error":"rate_limit_exceeded"}')]);
    final result = await client.poll('https://traces.test', 'device-code');
    expect(result.status, DevicePairingPollStatus.slowDown);
  });

  test('poll running without a response throws ApiException', () async {
    final adapter = _RecordingAdapter([]);
    final dio = Dio()..httpClientAdapter = adapter;
    final client = DevicePairingClient(dio: dio);
    await expectLater(
      client.poll('https://traces.test', 'device-code'),
      throwsA(isA<ApiException>()),
    );
  });
}

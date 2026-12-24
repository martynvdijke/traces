import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/api/api_client.dart';

class _JsonAdapter implements HttpClientAdapter {
  _JsonAdapter(this.body);

  final String body;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    return ResponseBody.fromString(
      body,
      200,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

ApiClient _clientReturning(String body) {
  final dio = Dio()..httpClientAdapter = _JsonAdapter(body);
  return ApiClient(baseUrl: 'https://traces.test', dio: dio);
}

void main() {
  group('checkSetup', () {
    test('asks for setup when the server has no admin yet', () async {
      expect(await _clientReturning('{"setup":false}').checkSetup(), isTrue);
    });

    test('does not ask for setup once an admin exists', () async {
      expect(await _clientReturning('{"setup":true}').checkSetup(), isFalse);
    });
  });

  group('parseSetCookie', () {
    test('extracts the session cookie value from Set-Cookie headers', () {
      expect(
        parseSessionCookie([
          'session=abc123; Path=/; HttpOnly; Max-Age=86400; SameSite=Lax',
        ]),
        'abc123',
      );
    });

    test('finds the session cookie among other Set-Cookie headers', () {
      expect(
        parseSetCookie([
          'theme=dark; Path=/',
          'session=zzz; Path=/',
        ], 'session'),
        'zzz',
      );
    });

    test('returns null when the cookie is absent', () {
      expect(parseSessionCookie(['other=1; Path=/']), isNull);
      expect(parseSessionCookie(null), isNull);
      expect(parseSessionCookie(const []), isNull);
    });

    test('returns null when the cookie was cleared', () {
      expect(parseSessionCookie(['session=; Path=/; Max-Age=0']), isNull);
    });
  });

  group('parseCookieHeader', () {
    test('finds a cookie inside a request Cookie header', () {
      expect(
        parseCookieHeader('a=1; session=xyz789; b=2', 'session'),
        'xyz789',
      );
    });

    test('trims surrounding whitespace', () {
      expect(parseCookieHeader('  session = spaced  ', 'session'), 'spaced');
    });

    test('returns null for missing or empty input', () {
      expect(parseCookieHeader(null, 'session'), isNull);
      expect(parseCookieHeader('', 'session'), isNull);
      expect(parseCookieHeader('a=1; b=2', 'session'), isNull);
      expect(parseCookieHeader('session=', 'session'), isNull);
    });
  });
}

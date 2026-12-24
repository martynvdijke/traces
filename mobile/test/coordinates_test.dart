import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/utils/coordinates.dart';

void main() {
  group('formatCoordinates', () {
    test('formats hemispheres and five decimal places', () {
      expect(formatCoordinates(52.1082, 4.2734), '52.10820° N, 4.27340° E');
      expect(formatCoordinates(-33.9249, -18.4241), '33.92490° S, 18.42410° W');
    });

    test('formats a plain pair', () {
      expect(formatCoordinatePair(52.1082, 4.2734), '52.10820, 4.27340');
    });
  });

  group('parseCoordinate', () {
    test('accepts dots, decimal commas and degree signs', () {
      expect(parseCoordinate('52.1082'), closeTo(52.1082, 1e-9));
      expect(parseCoordinate(' 52,1082 '), closeTo(52.1082, 1e-9));
      expect(parseCoordinate('-4.2734°'), closeTo(-4.2734, 1e-9));
      expect(parseCoordinate(''), isNull);
      expect(parseCoordinate('north'), isNull);
    });
  });

  group('parseCoordinatePair', () {
    test('treats two blank fields as cleared coordinates', () {
      final result = parseCoordinatePair('', '  ');
      expect(result.hasError, isFalse);
      expect(result.isEmpty, isTrue);
      expect(result.latitude, isNull);
      expect(result.longitude, isNull);
    });

    test('accepts a valid pair', () {
      final result = parseCoordinatePair('52.1082', '4.2734');
      expect(result.hasError, isFalse);
      expect(result.isEmpty, isFalse);
      expect(result.latitude, closeTo(52.1082, 1e-9));
      expect(result.longitude, closeTo(4.2734, 1e-9));
    });

    test('requires both fields when only one is filled', () {
      final result = parseCoordinatePair('52.1082', '');
      expect(result.hasError, isTrue);
      expect(result.error, contains('both'));
    });

    test('rejects non-numeric values', () {
      expect(
        parseCoordinatePair('abc', '4').error,
        'Latitude must be a number.',
      );
      expect(
        parseCoordinatePair('52', 'abc').error,
        'Longitude must be a number.',
      );
    });

    test('rejects out-of-range latitude and longitude', () {
      expect(
        parseCoordinatePair('90.1', '4').error,
        'Latitude must be between -90 and 90.',
      );
      expect(
        parseCoordinatePair('-90.1', '4').error,
        'Latitude must be between -90 and 90.',
      );
      expect(
        parseCoordinatePair('52', '180.1').error,
        'Longitude must be between -180 and 180.',
      );
      expect(
        parseCoordinatePair('52', '-180.1').error,
        'Longitude must be between -180 and 180.',
      );
    });

    test('accepts the boundary values', () {
      final result = parseCoordinatePair('-90', '180');
      expect(result.hasError, isFalse);
      expect(result.latitude, -90);
      expect(result.longitude, 180);
    });
  });
}

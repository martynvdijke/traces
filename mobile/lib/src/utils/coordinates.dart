/// Helpers for displaying, typing, and validating GPS coordinates.
library;

/// Formats a coordinate as a readable pair with hemisphere letters,
/// e.g. `52.10820° N, 4.27340° E`.
String formatCoordinates(
  double latitude,
  double longitude, {
  int fractionDigits = 5,
}) {
  final latHemisphere = latitude < 0 ? 'S' : 'N';
  final lngHemisphere = longitude < 0 ? 'W' : 'E';
  final lat = latitude.abs().toStringAsFixed(fractionDigits);
  final lng = longitude.abs().toStringAsFixed(fractionDigits);
  return '$lat° $latHemisphere, $lng° $lngHemisphere';
}

/// Formats a coordinate pair as plain decimals, e.g. `52.10820, 4.27340`.
String formatCoordinatePair(
  double latitude,
  double longitude, {
  int fractionDigits = 5,
}) =>
    '${latitude.toStringAsFixed(fractionDigits)}, '
    '${longitude.toStringAsFixed(fractionDigits)}';

/// Parses a typed coordinate, accepting a dot or a decimal comma.
double? parseCoordinate(String raw) {
  final normalized = raw.trim().replaceAll('°', '').replaceAll(',', '.');
  if (normalized.isEmpty) return null;
  return double.tryParse(normalized);
}

/// Outcome of validating a latitude/longitude text pair.
class CoordinatePairResult {
  const CoordinatePairResult._({this.latitude, this.longitude, this.error});

  final double? latitude;
  final double? longitude;
  final String? error;

  bool get hasError => error != null;

  /// True when both fields were left blank, meaning "no coordinates".
  bool get isEmpty => !hasError && latitude == null && longitude == null;
}

/// Validates a latitude/longitude text pair as a whole.
///
/// Both fields may be blank (coordinates cleared), otherwise both must parse
/// as numbers within their geographic ranges.
CoordinatePairResult parseCoordinatePair(
  String latitudeText,
  String longitudeText,
) {
  final latText = latitudeText.trim();
  final lngText = longitudeText.trim();
  if (latText.isEmpty && lngText.isEmpty) {
    return const CoordinatePairResult._();
  }
  if (latText.isEmpty || lngText.isEmpty) {
    return const CoordinatePairResult._(
      error: 'Enter both latitude and longitude, or clear both.',
    );
  }
  final latitude = parseCoordinate(latText);
  if (latitude == null) {
    return const CoordinatePairResult._(error: 'Latitude must be a number.');
  }
  if (latitude < -90 || latitude > 90) {
    return const CoordinatePairResult._(
      error: 'Latitude must be between -90 and 90.',
    );
  }
  final longitude = parseCoordinate(lngText);
  if (longitude == null) {
    return const CoordinatePairResult._(error: 'Longitude must be a number.');
  }
  if (longitude < -180 || longitude > 180) {
    return const CoordinatePairResult._(
      error: 'Longitude must be between -180 and 180.',
    );
  }
  return CoordinatePairResult._(latitude: latitude, longitude: longitude);
}

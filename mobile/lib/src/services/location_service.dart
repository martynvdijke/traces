import 'package:geolocator/geolocator.dart';

import '../utils/coordinates.dart';

/// Result of asking the device for its current position.
class LocationOutcome {
  const LocationOutcome({this.latitude, this.longitude, required this.message});

  final double? latitude;
  final double? longitude;
  final String message;

  bool get hasFix => latitude != null && longitude != null;
}

/// Resolves the current GPS position with friendly failure messages.
///
/// Shared by capture and edit so both flows ask for the same permissions and
/// report the same guidance when location services or permissions are off.
Future<LocationOutcome> resolveCurrentLocation() async {
  try {
    if (!await Geolocator.isLocationServiceEnabled()) {
      return const LocationOutcome(message: 'Location services are disabled');
    }
    var permission = await Geolocator.checkPermission();
    if (permission == LocationPermission.denied) {
      permission = await Geolocator.requestPermission();
    }
    if (permission == LocationPermission.denied ||
        permission == LocationPermission.deniedForever) {
      return const LocationOutcome(message: 'Location permission denied');
    }
    final position = await Geolocator.getCurrentPosition(
      locationSettings: const LocationSettings(
        accuracy: LocationAccuracy.high,
        timeLimit: Duration(seconds: 20),
      ),
    );
    return LocationOutcome(
      latitude: position.latitude,
      longitude: position.longitude,
      message:
          'GPS attached '
          '(${formatCoordinates(position.latitude, position.longitude)})',
    );
  } catch (error) {
    return LocationOutcome(message: 'Could not determine location: $error');
  }
}

import '../../data/api/server_url.dart';
import '../../data/models/timeline_event.dart';

/// State of the Cast session as reported by the platform channel.
enum CastConnectionState { idle, connecting, connected, failed }

CastConnectionState castConnectionStateFromWire(Object? value) {
  switch (value) {
    case 'connecting':
      return CastConnectionState.connecting;
    case 'connected':
      return CastConnectionState.connected;
    case 'failed':
      return CastConnectionState.failed;
    case 'idle':
    default:
      return CastConnectionState.idle;
  }
}

/// A Cast-capable route discovered by the platform.
class CastDevice {
  const CastDevice({required this.id, required this.name});

  final String id;
  final String name;

  factory CastDevice.fromMap(Object? raw) {
    if (raw is! Map) return const CastDevice(id: '', name: '');
    final id = raw['id']?.toString() ?? '';
    final name = raw['name']?.toString().trim() ?? '';
    return CastDevice(id: id, name: name.isEmpty ? 'Cast device' : name);
  }

  @override
  bool operator ==(Object other) =>
      other is CastDevice && other.id == id && other.name == name;

  @override
  int get hashCode => Object.hash(id, name);

  @override
  String toString() => 'CastDevice($id, $name)';
}

/// Session snapshot received from the `state` event channel.
class CastSessionStatus {
  const CastSessionStatus({
    this.state = CastConnectionState.idle,
    this.deviceName = '',
    this.error = '',
  });

  final CastConnectionState state;
  final String deviceName;
  final String error;

  factory CastSessionStatus.fromMap(Object? raw) {
    if (raw is! Map) return const CastSessionStatus();
    return CastSessionStatus(
      state: castConnectionStateFromWire(raw['state'] ?? raw['status']),
      deviceName: raw['deviceName']?.toString() ?? '',
      error: raw['error']?.toString() ?? '',
    );
  }

  @override
  bool operator ==(Object other) =>
      other is CastSessionStatus &&
      other.state == state &&
      other.deviceName == deviceName &&
      other.error == error;

  @override
  int get hashCode => Object.hash(state, deviceName, error);
}

/// Playback snapshot from the `media_status` event channel.
class CastMediaStatus {
  const CastMediaStatus({
    this.playerState = 'idle',
    this.isPlaying = false,
    this.currentTime = 0,
    this.duration = 0,
  });

  final String playerState;
  final bool isPlaying;
  final double currentTime;
  final double duration;

  factory CastMediaStatus.fromMap(Object? raw) {
    if (raw is! Map) return const CastMediaStatus();
    return CastMediaStatus(
      playerState: raw['playerState']?.toString() ?? 'idle',
      isPlaying: raw['isPlaying'] == true,
      currentTime: _asDouble(raw['currentTime']),
      duration: _asDouble(raw['duration']),
    );
  }

  static double _asDouble(Object? value) {
    if (value is num) return value.toDouble();
    if (value is String) return double.tryParse(value) ?? 0;
    return 0;
  }
}

/// A single image to display on the Default Media Receiver.
class CastMediaRequest {
  const CastMediaRequest({
    required this.url,
    required this.contentType,
    this.title = '',
    this.subtitle = '',
    this.isVideo = false,
  });

  final String url;
  final String contentType;
  final String title;
  final String subtitle;
  final bool isVideo;

  Map<String, Object?> toMap() => {
    'url': url,
    'contentType': contentType,
    'title': title,
    'subtitle': subtitle,
    'isVideo': isVideo,
  };

  @override
  bool operator ==(Object other) =>
      other is CastMediaRequest &&
      other.url == url &&
      other.contentType == contentType &&
      other.title == title &&
      other.subtitle == subtitle &&
      other.isVideo == isVideo;

  @override
  int get hashCode => Object.hash(url, contentType, title, subtitle, isVideo);
}

/// The immutable snapshot the UI watches.
class CastState {
  const CastState({
    this.available = false,
    this.initialized = false,
    this.devices = const [],
    this.session = const CastSessionStatus(),
    this.mediaStatus,
    this.error = '',
    this.errorSeq = 0,
  });

  final bool available;
  final bool initialized;
  final List<CastDevice> devices;
  final CastSessionStatus session;
  final CastMediaStatus? mediaStatus;
  final String error;
  final int errorSeq;

  bool get isConnected => session.state == CastConnectionState.connected;

  CastState copyWith({
    bool? available,
    bool? initialized,
    List<CastDevice>? devices,
    CastSessionStatus? session,
    CastMediaStatus? mediaStatus,
    bool clearMediaStatus = false,
    String? error,
    int? errorSeq,
  }) {
    return CastState(
      available: available ?? this.available,
      initialized: initialized ?? this.initialized,
      devices: devices ?? this.devices,
      session: session ?? this.session,
      mediaStatus: clearMediaStatus ? null : (mediaStatus ?? this.mediaStatus),
      error: error ?? this.error,
      errorSeq: errorSeq ?? this.errorSeq,
    );
  }
}

/// Image extensions the Default Media Receiver can display.
const Map<String, String> _imageMimeTypes = {
  'jpg': 'image/jpeg',
  'jpeg': 'image/jpeg',
  'png': 'image/png',
  'gif': 'image/gif',
  'webp': 'image/webp',
  'bmp': 'image/bmp',
};

/// Derives the image MIME type from a URL's path.
///
/// Returns null for formats the receiver cannot render (SVG, AVIF, TIFF,
/// HEIC, ...) and for URLs without a recognised image extension.
String? castImageContentType(String url) {
  final uri = Uri.tryParse(url);
  if (uri == null || uri.path.isEmpty) return null;
  final path = uri.path;
  final lastDot = path.lastIndexOf('.');
  if (lastDot < 0 || lastDot == path.length - 1) return null;
  final extension = path.substring(lastDot + 1).toLowerCase();
  return _imageMimeTypes[extension];
}

bool _isImageEvent(TimelineEvent event) =>
    event.mediaType == 'image' ||
    event.mediaType == 'boardgame' ||
    event.mediaType.isEmpty;

/// Builds a Cast request for [event], or null when the item cannot be cast.
///
/// Only images with an absolute HTTP(S) URL and a receiver-supported format
/// are castable. Relative URLs are resolved against [baseUrl] first.
CastMediaRequest? castMediaForEvent(TimelineEvent event, String baseUrl) {
  if (!_isImageEvent(event)) return null;
  final source = event.mediaUrl.isNotEmpty ? event.mediaUrl : event.previewUrl;
  if (source.isEmpty) return null;
  final resolved = absoluteUrl(baseUrl, source);
  final uri = Uri.tryParse(resolved);
  if (uri == null ||
      (uri.scheme != 'http' && uri.scheme != 'https') ||
      uri.host.isEmpty) {
    return null;
  }
  final contentType = castImageContentType(resolved);
  if (contentType == null) return null;
  final title = event.title.trim();
  final subtitle = event.location.trim().isNotEmpty
      ? event.location.trim()
      : event.date.trim();
  return CastMediaRequest(
    url: resolved,
    contentType: contentType,
    title: title.isEmpty ? 'TRACES' : title,
    subtitle: subtitle,
    isVideo: false,
  );
}

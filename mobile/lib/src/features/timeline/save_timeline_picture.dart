import '../../data/api/server_url.dart';
import '../../data/models/timeline_event.dart';
import '../../state/providers.dart';

/// Whether [mediaType] is rendered as a picture in the timeline feed and
/// lightbox (everything that is not a video or audio attachment).
bool isPictureMediaType(String mediaType) =>
    mediaType == 'image' ||
    mediaType == 'boardgame' ||
    mediaType.isEmpty;

/// The picture URL for [event], resolved against [baseUrl].
String timelinePictureUrl(TimelineEvent event, String baseUrl) => absoluteUrl(
  baseUrl,
  event.mediaUrl.isNotEmpty ? event.mediaUrl : event.previewUrl,
);

/// Downloads the picture behind [event] and saves it to the device gallery
/// under a deterministic name (`traces_<event id>`). Returns the fetched URL.
///
/// Throws when there is no URL, the download fails, or the gallery rejects
/// the bytes; callers turn that into a non-fatal message.
Future<String> saveTimelinePicture({
  required TimelineEvent event,
  required String baseUrl,
  required MediaBytesDownloader download,
  required GalleryImageBytesSaver saveBytes,
}) async {
  final url = timelinePictureUrl(event, baseUrl);
  if (url.isEmpty) {
    throw StateError('This memory has no picture to save');
  }
  final bytes = await download(url);
  await saveBytes(bytes, 'traces_${event.id}');
  return url;
}

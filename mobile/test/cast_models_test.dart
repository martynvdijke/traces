import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/core/cast/cast_models.dart';
import 'package:traces/src/data/models/timeline_event.dart';

void main() {
  group('castMediaForEvent', () {
    test('resolves relative media URL against the server base URL', () {
      const event = TimelineEvent(
        id: 1,
        title: 'Holiday',
        date: '2026-08-01',
        location: 'Lisbon',
        mediaType: 'image',
        mediaUrl: '/media/ab/photo.JPG',
      );

      final media = castMediaForEvent(event, 'https://traces.test/');

      expect(media, isNotNull);
      expect(media!.url, 'https://traces.test/media/ab/photo.JPG');
      expect(media.contentType, 'image/jpeg');
      expect(media.title, 'Holiday');
      expect(media.subtitle, 'Lisbon');
      expect(media.isVideo, isFalse);
    });

    test('uses previewUrl fallback when mediaUrl is empty', () {
      const event = TimelineEvent(
        id: 2,
        title: 'Thumb',
        mediaType: '',
        thumbnail: '/media/thumb.png',
      );

      final media = castMediaForEvent(event, 'https://traces.test');

      expect(media?.url, 'https://traces.test/media/thumb.png');
      expect(media?.contentType, 'image/png');
    });

    test('derives MIME type without query string', () {
      const event = TimelineEvent(
        id: 3,
        mediaType: 'image',
        mediaUrl: '/media/a.webp?v=2',
      );

      expect(
        castMediaForEvent(event, 'https://traces.test')?.contentType,
        'image/webp',
      );
    });

    test('rejects non-image media types', () {
      for (final type in ['video', 'audio']) {
        final event = TimelineEvent(mediaType: type, mediaUrl: '/media/a.jpg');
        expect(castMediaForEvent(event, 'https://traces.test'), isNull);
      }
    });

    test('rejects SVG, AVIF and TIFF images', () {
      for (final ext in ['svg', 'avif', 'tif', 'tiff', 'heic']) {
        final event = TimelineEvent(
          mediaType: 'image',
          mediaUrl: '/media/a.$ext',
        );
        expect(
          castMediaForEvent(event, 'https://traces.test'),
          isNull,
          reason: '$ext cannot be rendered by the Default Media Receiver',
        );
      }
    });

    test('rejects URLs that stay relative without a base URL', () {
      const event = TimelineEvent(mediaType: 'image', mediaUrl: '/media/a.jpg');

      expect(castMediaForEvent(event, ''), isNull);
    });

    test('accepts already absolute URLs', () {
      const event = TimelineEvent(
        mediaType: 'image',
        mediaUrl: 'https://cdn.test/a.gif',
      );

      final media = castMediaForEvent(event, 'https://traces.test');
      expect(media?.url, 'https://cdn.test/a.gif');
      expect(media?.contentType, 'image/gif');
      expect(media?.title, 'TRACES');
    });
  });
}

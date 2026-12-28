import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:image_picker/image_picker.dart';
import 'package:traces/src/data/models/event_filter.dart';
import 'package:traces/src/data/models/person.dart';
import 'package:traces/src/data/models/person_events.dart';
import 'package:traces/src/data/models/timeline_event.dart';
import 'package:traces/src/data/models/upload_result.dart';
import 'package:traces/src/data/repositories/events_repository.dart';
import 'package:traces/src/data/repositories/media_repository.dart';
import 'package:traces/src/data/repositories/persons_repository.dart';
import 'package:traces/src/features/capture/capture_screen.dart';
import 'package:traces/src/state/providers.dart';
import 'package:traces/src/theme.dart';

class _FakeAuthController extends AuthController {
  @override
  AuthState build() => const AuthState(
    status: AuthStatus.authenticated,
    serverUrl: 'https://traces.test',
    username: 'demo',
  );
}

class _FakeImagePicker implements ImagePicker {
  _FakeImagePicker({required this.image, this.video});

  final XFile? image;
  final XFile? video;
  final List<ImageSource> imageCalls = <ImageSource>[];
  final List<ImageSource> videoCalls = <ImageSource>[];

  @override
  Future<XFile?> pickImage({
    required ImageSource source,
    double? maxWidth,
    double? maxHeight,
    int? imageQuality,
    CameraDevice preferredCameraDevice = CameraDevice.rear,
    bool requestFullMetadata = true,
  }) async {
    imageCalls.add(source);
    return image;
  }

  @override
  Future<XFile?> pickVideo({
    required ImageSource source,
    CameraDevice preferredCameraDevice = CameraDevice.rear,
    Duration? maxDuration,
  }) async {
    videoCalls.add(source);
    return video;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeMediaRepository implements MediaRepository {
  final List<String> uploads = <String>[];

  @override
  Future<UploadResult> upload({
    required String filePath,
    required String mediaType,
    void Function(int sent, int total)? onProgress,
  }) async {
    uploads.add(filePath);
    onProgress?.call(1, 1);
    return UploadResult(url: '/media/ab/upload.jpg', mediaType: mediaType);
  }
}

class _FakeEventsRepository implements EventsRepository {
  final List<TimelineEvent> saved = <TimelineEvent>[];

  @override
  Future<List<TimelineEvent>> fetchTimeline(EventFilter filter) async =>
      const [];

  @override
  Future<TimelineEvent> saveEvent(TimelineEvent event) async {
    saved.add(event);
    return event;
  }

  @override
  Future<void> deleteEvent(int id) async {}

  @override
  Future<void> toggleFavorite(int id) async {}
}

class _FakePersonsRepository implements PersonsRepository {
  @override
  Future<List<Person>> fetchPersons({String query = ''}) async => const [];

  @override
  Future<PersonEvents> fetchPersonEvents(int personId) =>
      throw UnimplementedError();

  @override
  Future<List<String>> autocomplete(String field, String query) async =>
      const [];
}

class _Harness {
  _Harness({
    required this.picker,
    required this.media,
    required this.events,
    required this.savedToGallery,
  });

  final _FakeImagePicker picker;
  final _FakeMediaRepository media;
  final _FakeEventsRepository events;
  final List<String> savedToGallery;
}

Future<_Harness> _pumpCapture(
  WidgetTester tester, {
  required XFile? image,
  XFile? video,
  Future<void> Function(String path)? gallerySaver,
}) async {
  tester.view.physicalSize = const Size(1000, 2400);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);

  final picker = _FakeImagePicker(image: image, video: video);
  final media = _FakeMediaRepository();
  final events = _FakeEventsRepository();
  final savedToGallery = <String>[];

  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        authControllerProvider.overrideWith(_FakeAuthController.new),
        imagePickerProvider.overrideWithValue(picker),
        galleryImageSaverProvider.overrideWithValue((path) async {
          savedToGallery.add(path);
          await gallerySaver?.call(path);
        }),
        mediaRepositoryProvider.overrideWithValue(media),
        eventsRepositoryProvider.overrideWithValue(events),
        personsRepositoryProvider.overrideWithValue(_FakePersonsRepository()),
      ],
      child: MaterialApp(
        theme: TracesTheme.light(),
        home: const Scaffold(body: CaptureScreen()),
      ),
    ),
  );
  await tester.pumpAndSettle();

  return _Harness(
    picker: picker,
    media: media,
    events: events,
    savedToGallery: savedToGallery,
  );
}

/// The capture screen starts a best-effort GPS lookup whose platform channel
/// stays pending in widget tests, keeping its spinner animating; pump fixed
/// frames instead of waiting for the tree to settle.
Future<void> _advance(WidgetTester tester) async {
  for (var i = 0; i < 6; i++) {
    await tester.pump(const Duration(milliseconds: 100));
  }
}

void main() {
  late Directory tempDir;
  late String photoPath;

  setUp(() {
    tempDir = Directory.systemTemp.createTempSync('capture_screen_test');
    final photo = File('${tempDir.path}/camera_shot.png')
      ..writeAsBytesSync(
        base64Decode(
          'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk'
          '+A8AAQUBAScY42YAAAAASUVORK5CYII=',
        ),
      );
    photoPath = photo.path;
  });

  tearDown(() {
    if (tempDir.existsSync()) tempDir.deleteSync(recursive: true);
  });

  testWidgets('camera capture saves the photo to the gallery once', (
    tester,
  ) async {
    final harness = await _pumpCapture(tester, image: XFile(photoPath));

    await tester.tap(find.byKey(const Key('capture-camera')));
    await _advance(tester);

    expect(harness.picker.imageCalls, [ImageSource.camera]);
    expect(harness.savedToGallery, [photoPath]);
    expect(find.text('camera_shot.png'), findsOneWidget);
  });

  testWidgets('gallery pick is not saved to the gallery again', (tester) async {
    final harness = await _pumpCapture(tester, image: XFile(photoPath));

    await tester.tap(find.byKey(const Key('capture-photo')));
    await _advance(tester);

    expect(harness.picker.imageCalls, [ImageSource.gallery]);
    expect(harness.savedToGallery, isEmpty);
    expect(find.text('camera_shot.png'), findsOneWidget);
  });

  testWidgets('gallery save failure still previews and uploads the capture', (
    tester,
  ) async {
    final harness = await _pumpCapture(
      tester,
      image: XFile(photoPath),
      gallerySaver: (_) async => throw Exception('gallery unavailable'),
    );

    await tester.tap(find.byKey(const Key('capture-camera')));
    await _advance(tester);

    expect(harness.savedToGallery, [photoPath]);
    expect(find.text('camera_shot.png'), findsOneWidget);

    await tester.enterText(find.byKey(const Key('capture-title')), 'Sunset');
    await tester.tap(find.byKey(const Key('capture-submit')));
    await _advance(tester);

    expect(harness.media.uploads, [photoPath]);
    expect(harness.events.saved, hasLength(1));
    expect(harness.events.saved.single.title, 'Sunset');
    expect(find.text('Saved “Sunset” to your timeline'), findsOneWidget);
  });

  testWidgets('video picking stays gallery-only', (tester) async {
    final videoPath = '${tempDir.path}/clip.mp4';
    final harness = await _pumpCapture(
      tester,
      image: null,
      video: XFile(videoPath),
    );

    await tester.tap(find.byKey(const Key('capture-video')));
    await _advance(tester);

    expect(harness.picker.videoCalls, [ImageSource.gallery]);
    expect(harness.savedToGallery, isEmpty);
    expect(find.text('clip.mp4'), findsOneWidget);
  });
}

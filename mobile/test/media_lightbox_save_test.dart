import 'dart:async';
import 'dart:typed_data';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/models/timeline_event.dart';
import 'package:traces/src/features/timeline/event_card.dart';
import 'package:traces/src/features/timeline/media_lightbox.dart';
import 'package:traces/src/state/providers.dart';

class _FakeAuthController extends AuthController {
  @override
  AuthState build() => const AuthState(
    status: AuthStatus.authenticated,
    serverUrl: 'https://traces.test',
    username: 'demo',
  );
}

const _photo = TimelineEvent(
  id: 10,
  title: 'First photo',
  date: '2026-08-01',
  mediaType: 'image',
  mediaUrl: '/media/aa/first.jpg',
);

const _secondPhoto = TimelineEvent(
  id: 20,
  title: 'Second photo',
  date: '2026-08-02',
  mediaType: 'boardgame',
  mediaUrl: '/media/bb/second.png',
);

const _video = TimelineEvent(
  id: 30,
  title: 'Holiday clip',
  date: '2026-08-03',
  mediaType: 'video',
  mediaUrl: '/media/cc/clip.mp4',
);

const _audio = TimelineEvent(
  id: 40,
  title: 'Voice note',
  date: '2026-08-04',
  mediaType: 'audio',
  mediaUrl: '/media/dd/note.m4a',
);

class _Recorder {
  final List<String> downloads = <String>[];
  final List<(Uint8List, String)> saves = <(Uint8List, String)>[];
  Future<Uint8List> Function(String url)? downloader;
  Future<void> Function(Uint8List bytes, String name)? saver;

  Future<Uint8List> download(String url) async {
    downloads.add(url);
    if (downloader != null) return downloader!(url);
    return url.endsWith('second.png')
        ? Uint8List.fromList([2, 2, 2])
        : Uint8List.fromList([1, 1, 1]);
  }

  Future<void> save(Uint8List bytes, String name) async {
    saves.add((bytes, name));
    await saver?.call(bytes, name);
  }
}

Future<void> _pumpLightbox(
  WidgetTester tester,
  List<TimelineEvent> items,
  _Recorder recorder, {
  int initialIndex = 0,
}) async {
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        mediaBytesDownloaderProvider.overrideWithValue(recorder.download),
        galleryImageBytesSaverProvider.overrideWithValue(recorder.save),
      ],
      child: MaterialApp(
        home: MediaLightbox(
          items: items,
          initialIndex: initialIndex,
          baseUrl: 'https://traces.test',
        ),
      ),
    ),
  );
  await tester.pump();
}

void main() {
  testWidgets('lightbox save action saves the current picture after swiping', (
    tester,
  ) async {
    final recorder = _Recorder();
    await _pumpLightbox(tester, const [_photo, _secondPhoto], recorder);

    await tester.tap(find.byKey(const Key('lightbox-save-picture')));
    await tester.pumpAndSettle();

    expect(recorder.downloads, ['https://traces.test/media/aa/first.jpg']);
    expect(recorder.saves, hasLength(1));
    expect(recorder.saves.single.$1, [1, 1, 1]);
    expect(recorder.saves.single.$2, 'traces_10');
    expect(find.text('Picture saved to your device'), findsOneWidget);

    await tester.drag(find.byType(PageView), const Offset(-600, 0));
    await tester.pumpAndSettle();
    expect(find.text('2 / 2'), findsOneWidget);

    await tester.tap(find.byKey(const Key('lightbox-save-picture')));
    await tester.pumpAndSettle();

    expect(recorder.downloads, [
      'https://traces.test/media/aa/first.jpg',
      'https://traces.test/media/bb/second.png',
    ]);
    expect(recorder.saves, hasLength(2));
    expect(recorder.saves.last.$1, [2, 2, 2]);
    expect(recorder.saves.last.$2, 'traces_20');
  });

  testWidgets('lightbox save button is hidden for video and audio', (
    tester,
  ) async {
    final recorder = _Recorder();
    await _pumpLightbox(tester, const [_video, _audio], recorder);

    expect(find.byKey(const Key('lightbox-save-picture')), findsNothing);

    await tester.drag(find.byType(PageView), const Offset(-600, 0));
    await tester.pumpAndSettle();
    expect(find.text('2 / 2'), findsOneWidget);
    expect(find.byKey(const Key('lightbox-save-picture')), findsNothing);
    expect(recorder.saves, isEmpty);
  });

  testWidgets('lightbox save button appears only while a picture is shown', (
    tester,
  ) async {
    final recorder = _Recorder();
    await _pumpLightbox(tester, const [_video, _photo], recorder);

    expect(find.byKey(const Key('lightbox-save-picture')), findsNothing);

    await tester.drag(find.byType(PageView), const Offset(-600, 0));
    await tester.pumpAndSettle();
    expect(find.text('2 / 2'), findsOneWidget);
    expect(find.byKey(const Key('lightbox-save-picture')), findsOneWidget);
  });

  testWidgets('lightbox save hides a non-fatal failure in a SnackBar', (
    tester,
  ) async {
    final recorder = _Recorder()
      ..downloader = (url) async => throw Exception('offline');
    await _pumpLightbox(tester, const [_photo], recorder);

    await tester.tap(find.byKey(const Key('lightbox-save-picture')));
    await tester.pumpAndSettle();

    expect(find.textContaining('Could not save picture'), findsOneWidget);
    expect(recorder.saves, isEmpty);
    // The lightbox stays usable and the action can be retried.
    expect(find.byType(MediaLightbox), findsOneWidget);
    final button = tester.widget<IconButton>(
      find.byKey(const Key('lightbox-save-picture')),
    );
    expect(button.onPressed, isNotNull);
  });

  testWidgets('lightbox save reports a gallery rejection without closing', (
    tester,
  ) async {
    final recorder = _Recorder()
      ..saver = (bytes, name) async => throw StateError('permission denied');
    await _pumpLightbox(tester, const [_photo], recorder);

    await tester.tap(find.byKey(const Key('lightbox-save-picture')));
    await tester.pumpAndSettle();

    expect(find.textContaining('Could not save picture'), findsOneWidget);
    expect(find.byType(MediaLightbox), findsOneWidget);
  });

  testWidgets('lightbox save ignores duplicate taps while a save runs', (
    tester,
  ) async {
    final pending = Completer<Uint8List>();
    final recorder = _Recorder()..downloader = (url) => pending.future;
    await _pumpLightbox(tester, const [_photo], recorder);

    await tester.tap(find.byKey(const Key('lightbox-save-picture')));
    await tester.pump();

    final busy = tester.widget<IconButton>(
      find.byKey(const Key('lightbox-save-picture')),
    );
    expect(busy.onPressed, isNull);

    await tester.tap(
      find.byKey(const Key('lightbox-save-picture')),
      warnIfMissed: false,
    );
    await tester.pump();
    expect(recorder.downloads, hasLength(1));

    pending.complete(Uint8List.fromList([1, 1, 1]));
    await tester.pumpAndSettle();
    expect(recorder.saves, hasLength(1));
  });

  testWidgets('EventCard menu saves an image event to the device', (
    tester,
  ) async {
    final recorder = _Recorder();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          authControllerProvider.overrideWith(_FakeAuthController.new),
          mediaBytesDownloaderProvider.overrideWithValue(recorder.download),
          galleryImageBytesSaverProvider.overrideWithValue(recorder.save),
        ],
        child: const MaterialApp(
          home: Scaffold(body: EventCard(event: _photo)),
        ),
      ),
    );
    await tester.pump();

    await tester.tap(find.byIcon(Icons.more_vert));
    await tester.pumpAndSettle();
    expect(
      find.byKey(const Key('event-save-picture-10')),
      findsOneWidget,
    );

    await tester.tap(find.byKey(const Key('event-save-picture-10')));
    await tester.pumpAndSettle();

    expect(recorder.downloads, ['https://traces.test/media/aa/first.jpg']);
    expect(recorder.saves.single.$2, 'traces_10');
    expect(find.text('Picture saved to your device'), findsOneWidget);
  });

  testWidgets('EventCard menu omits Save photo for video events', (
    tester,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          authControllerProvider.overrideWith(_FakeAuthController.new),
        ],
        child: const MaterialApp(
          home: Scaffold(body: EventCard(event: _video)),
        ),
      ),
    );
    await tester.pump();

    await tester.tap(find.byIcon(Icons.more_vert));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('event-save-picture-30')), findsNothing);
    expect(find.byKey(const Key('event-edit-30')), findsOneWidget);
  });

  test('bytes saver and downloader providers accept test overrides', () async {
    final recorder = _Recorder();
    final container = ProviderContainer(
      overrides: [
        mediaBytesDownloaderProvider.overrideWithValue(recorder.download),
        galleryImageBytesSaverProvider.overrideWithValue(recorder.save),
      ],
    );
    addTearDown(container.dispose);

    final bytes = await container.read(mediaBytesDownloaderProvider)(
      'https://traces.test/media/aa/first.jpg',
    );
    await container.read(galleryImageBytesSaverProvider)(bytes, 'traces_10');

    expect(bytes, [1, 1, 1]);
    expect(recorder.downloads, ['https://traces.test/media/aa/first.jpg']);
    expect(recorder.saves.single.$2, 'traces_10');
  });
}

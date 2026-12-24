import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/core/cast/cast_button.dart';
import 'package:traces/src/core/cast/cast_models.dart';
import 'package:traces/src/core/cast/cast_service.dart';
import 'package:traces/src/features/timeline/media_lightbox.dart';
import 'package:traces/src/data/models/timeline_event.dart';

const StandardMethodCodec _codec = StandardMethodCodec();

class _CastChannels {
  _CastChannels({this.available = true}) {
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    _messenger = messenger;
    messenger.setMockMethodCallHandler(
      const MethodChannel(castMethodChannelName),
      (call) async {
        calls.add(call);
        if (call.method == 'loadMedia') {
          loadRequests.add(Map<String, Object?>.from(call.arguments as Map));
        }
        if (call.method == 'isAvailable') return available;
        return null;
      },
    );
    for (final name in [
      castDevicesChannelName,
      castStateChannelName,
      castMediaStatusChannelName,
    ]) {
      messenger.setMockMethodCallHandler(
        MethodChannel(name),
        (_) async => null,
      );
    }
  }

  late final TestDefaultBinaryMessenger _messenger;
  final List<MethodCall> calls = [];
  final List<Map<String, Object?>> loadRequests = [];
  bool available;

  MethodCall? callNamed(String name) {
    for (final call in calls.reversed) {
      if (call.method == name) return call;
    }
    return null;
  }

  Future<void> emit(String channel, Object? event) async {
    await _messenger.handlePlatformMessage(
      channel,
      _codec.encodeSuccessEnvelope(event),
      (_) {},
    );
  }

  Future<void> dispose() async {
    _messenger.setMockMethodCallHandler(
      const MethodChannel(castMethodChannelName),
      null,
    );
    for (final name in [
      castDevicesChannelName,
      castStateChannelName,
      castMediaStatusChannelName,
    ]) {
      _messenger.setMockMethodCallHandler(MethodChannel(name), null);
    }
  }
}

CastMediaRequest _media(String name) => CastMediaRequest(
  url: 'https://traces.test/media/$name.jpg',
  contentType: 'image/jpeg',
  title: name,
);

Widget _buttonApp(CastMediaRequest? media) => ProviderScope(
  child: MaterialApp(
    home: Scaffold(
      appBar: AppBar(actions: [CastButton(media: media)]),
    ),
  ),
);

void main() {
  testWidgets('cast button is hidden when Cast is unavailable', (tester) async {
    final channels = _CastChannels(available: false);
    addTearDown(channels.dispose);

    await tester.pumpWidget(_buttonApp(_media('a')));
    await tester.pump();
    await tester.pump();

    expect(find.byKey(const Key('cast-button')), findsNothing);
  });

  testWidgets('cast button is disabled for unsupported media', (tester) async {
    final channels = _CastChannels();
    addTearDown(channels.dispose);

    await tester.pumpWidget(_buttonApp(null));
    await tester.pump();
    await tester.pump();

    final button = tester.widget<IconButton>(
      find.byKey(const Key('cast-button')),
    );
    expect(button.onPressed, isNull);
  });

  testWidgets('discovers, connects, and disconnects from the device sheet', (
    tester,
  ) async {
    final channels = _CastChannels();
    addTearDown(channels.dispose);

    await tester.pumpWidget(_buttonApp(_media('a')));
    await tester.pump();
    await tester.pump();

    final castButton = find.byKey(const Key('cast-button'));
    expect(castButton, findsOneWidget);
    expect(tester.widget<IconButton>(castButton).onPressed, isNotNull);

    await tester.tap(castButton);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));

    expect(channels.callNamed('startDiscovery'), isNotNull);
    expect(find.text('Looking for devices…'), findsOneWidget);

    await channels.emit(castDevicesChannelName, [
      {'id': 'route-1', 'name': 'Living Room TV'},
    ]);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Living Room TV'), findsOneWidget);

    await tester.tap(find.text('Living Room TV'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(channels.callNamed('selectDevice')?.arguments, {
      'deviceId': 'route-1',
    });
    expect(find.text('Stop casting'), findsNothing);

    await channels.emit(castStateChannelName, {
      'state': 'connected',
      'deviceName': 'Living Room TV',
      'error': '',
    });
    await tester.pump();
    await tester.pump();
    expect(find.byIcon(Icons.cast_connected), findsOneWidget);
    expect(channels.loadRequests, hasLength(1));

    await tester.tap(castButton);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.text('Stop casting'), findsOneWidget);
    expect(find.text('Living Room TV'), findsOneWidget);

    await tester.tap(find.byKey(const Key('cast-stop-button')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(channels.callNamed('disconnect'), isNotNull);
    expect(find.byIcon(Icons.cast), findsOneWidget);
  });

  testWidgets('shows a snack bar when the Cast session fails', (tester) async {
    final channels = _CastChannels();
    addTearDown(channels.dispose);

    await tester.pumpWidget(_buttonApp(_media('a')));
    await tester.pump();
    await tester.pump();

    await channels.emit(castStateChannelName, {
      'state': 'failed',
      'deviceName': '',
      'error': 'Casting device unreachable',
    });
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));

    expect(find.text('Casting device unreachable'), findsOneWidget);
  });

  testWidgets('lightbox loads resolved current image and ignores SVG page', (
    tester,
  ) async {
    final channels = _CastChannels();
    addTearDown(channels.dispose);

    const items = [
      TimelineEvent(
        id: 1,
        title: 'Photo',
        date: '2026-08-01',
        mediaType: 'image',
        mediaUrl: '/media/ab/photo.jpg',
      ),
      TimelineEvent(
        id: 2,
        title: 'Vector',
        date: '2026-08-02',
        mediaType: 'image',
        mediaUrl: '/media/ab/vector.svg',
      ),
    ];

    await tester.pumpWidget(
      ProviderScope(
        child: MaterialApp(
          home: MediaLightbox(
            items: items,
            initialIndex: 0,
            baseUrl: 'https://traces.test',
          ),
        ),
      ),
    );
    await tester.pump();
    await tester.pump();
    await channels.emit(castStateChannelName, {
      'state': 'connected',
      'deviceName': 'Living Room TV',
      'error': '',
    });
    await tester.pump();
    await tester.pump();

    expect(channels.loadRequests, hasLength(1));
    expect(
      channels.loadRequests.single['url'],
      'https://traces.test/media/ab/photo.jpg',
    );
    expect(channels.loadRequests.single['contentType'], 'image/jpeg');
    expect(channels.loadRequests.single['title'], 'Photo');

    await tester.drag(find.byType(PageView), const Offset(-600, 0));
    await tester.pumpAndSettle();

    expect(find.text('2 / 2'), findsOneWidget);
    expect(channels.loadRequests, hasLength(1));
  });

  testWidgets('lightbox disables casting for unsupported first item', (
    tester,
  ) async {
    final channels = _CastChannels();
    addTearDown(channels.dispose);

    const items = [
      TimelineEvent(
        id: 2,
        title: 'Vector',
        mediaType: 'image',
        mediaUrl: '/media/ab/vector.svg',
      ),
    ];

    await tester.pumpWidget(
      ProviderScope(
        child: MaterialApp(
          home: MediaLightbox(
            items: items,
            initialIndex: 0,
            baseUrl: 'https://traces.test',
          ),
        ),
      ),
    );
    await tester.pump();
    await tester.pump();

    final button = tester.widget<IconButton>(
      find.byKey(const Key('cast-button')),
    );
    expect(button.onPressed, isNull);
  });

  testWidgets('lightbox disables casting when base URL is missing', (
    tester,
  ) async {
    final channels = _CastChannels();
    addTearDown(channels.dispose);

    const items = [
      TimelineEvent(
        id: 1,
        title: 'Photo',
        mediaType: 'image',
        mediaUrl: '/media/ab/photo.jpg',
      ),
    ];

    await tester.pumpWidget(
      ProviderScope(
        child: MaterialApp(
          home: MediaLightbox(items: items, initialIndex: 0, baseUrl: ''),
        ),
      ),
    );
    await tester.pump();
    await tester.pump();

    final button = tester.widget<IconButton>(
      find.byKey(const Key('cast-button')),
    );
    expect(button.onPressed, isNull);
  });
}

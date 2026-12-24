import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/api/api_exception.dart';
import 'package:traces/src/data/models/event_filter.dart';
import 'package:traces/src/data/models/person.dart';
import 'package:traces/src/data/models/person_events.dart';
import 'package:traces/src/data/models/timeline_event.dart';
import 'package:traces/src/data/repositories/events_repository.dart';
import 'package:traces/src/data/repositories/persons_repository.dart';
import 'package:traces/src/features/timeline/edit_event_screen.dart';
import 'package:traces/src/features/timeline/event_card.dart';
import 'package:traces/src/state/providers.dart';
import 'package:traces/src/theme.dart';
import 'package:traces/src/utils/coordinates.dart';

class _FakeAuthController extends AuthController {
  @override
  AuthState build() => const AuthState(
    status: AuthStatus.authenticated,
    serverUrl: 'https://traces.test',
    username: 'demo',
  );
}

class _FakeEventsRepository implements EventsRepository {
  TimelineEvent? saved;
  Object? saveError;

  @override
  Future<List<TimelineEvent>> fetchTimeline(EventFilter filter) async =>
      const [];

  @override
  Future<TimelineEvent> saveEvent(TimelineEvent event) async {
    final error = saveError;
    if (error != null) throw error;
    saved = event;
    return event;
  }

  @override
  Future<void> deleteEvent(int id) async {}

  @override
  Future<void> toggleFavorite(int id) async {}
}

class _FakePersonsRepository implements PersonsRepository {
  _FakePersonsRepository(this.persons);

  final List<Person> persons;

  @override
  Future<List<Person>> fetchPersons({String query = ''}) async {
    final term = query.trim().toLowerCase();
    if (term.isEmpty) return persons;
    return persons
        .where((person) => person.name.toLowerCase().contains(term))
        .toList(growable: false);
  }

  @override
  Future<PersonEvents> fetchPersonEvents(int personId) =>
      throw UnimplementedError();

  @override
  Future<List<String>> autocomplete(String field, String query) async =>
      const [];
}

const TimelineEvent _existingEvent = TimelineEvent(
  id: 42,
  title: 'Beach day',
  description: 'Sunny afternoon',
  date: '2026-07-04',
  startTime: '09:00',
  endTime: '11:00',
  location: 'Scheveningen',
  mediaType: 'image',
  mediaUrl: '/media/ab/hash.jpg',
  thumbnail: '/media/ab/thumb.jpg',
  mediaCaption: 'Sunny',
  tags: 'sun, sea',
  isPublic: true,
  isFavorite: true,
  sortOrder: 3,
  personId: 3,
  personIds: [3],
  people: [Person(id: 3, name: 'Ada')],
  person: Person(id: 3, name: 'Ada'),
  latitude: 52.1082,
  longitude: 4.2734,
  recurring: 'yearly',
  weatherData: '{"temp":21}',
  userId: 7,
  revealAt: '2099-01-01T00:00:00Z',
  revealedAt: '2099-01-02T00:00:00Z',
);

class _Harness {
  _Harness(this.events, this.persons);

  final _FakeEventsRepository events;
  final _FakePersonsRepository persons;
}

Future<_Harness> _pumpEditScreen(
  WidgetTester tester, {
  TimelineEvent event = _existingEvent,
  List<Person> persons = const [
    Person(id: 3, name: 'Ada'),
    Person(id: 7, name: 'Grace'),
  ],
}) async {
  tester.view.physicalSize = const Size(1000, 2400);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);

  final events = _FakeEventsRepository();
  final personsRepository = _FakePersonsRepository(persons);

  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        eventsRepositoryProvider.overrideWithValue(events),
        personsRepositoryProvider.overrideWithValue(personsRepository),
        authControllerProvider.overrideWith(_FakeAuthController.new),
      ],
      child: MaterialApp(
        theme: TracesTheme.light(),
        home: Scaffold(
          body: Builder(
            builder: (context) => Center(
              child: FilledButton(
                key: const Key('open-edit'),
                onPressed: () => Navigator.of(context).push(
                  MaterialPageRoute<TimelineEvent>(
                    builder: (_) => EditEventScreen(event: event),
                  ),
                ),
                child: const Text('Open edit'),
              ),
            ),
          ),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
  await tester.tap(find.byKey(const Key('open-edit')));
  await tester.pumpAndSettle();
  return _Harness(events, personsRepository);
}

String _fieldText(WidgetTester tester, String key) {
  final field = tester.widget<TextField>(find.byKey(Key(key)));
  return field.controller?.text ?? '';
}

void main() {
  testWidgets(
    'edit screen prefills the memory and shows readable coordinates',
    (tester) async {
      await _pumpEditScreen(tester);

      expect(find.text('Edit memory'), findsOneWidget);
      expect(_fieldText(tester, 'edit-title'), 'Beach day');
      expect(_fieldText(tester, 'edit-description'), 'Sunny afternoon');
      expect(_fieldText(tester, 'edit-location'), 'Scheveningen');
      expect(_fieldText(tester, 'edit-tags'), 'sun, sea');
      expect(_fieldText(tester, 'edit-latitude'), '52.1082');
      expect(_fieldText(tester, 'edit-longitude'), '4.2734');
      expect(find.text(formatCoordinates(52.1082, 4.2734)), findsOneWidget);
      expect(find.text('Ada'), findsOneWidget);
      expect(find.byKey(const Key('edit-person-3')), findsOneWidget);
    },
  );

  testWidgets(
    'saving updates edited fields and preserves server-owned values',
    (tester) async {
      final harness = await _pumpEditScreen(tester);

      await tester.enterText(
        find.byKey(const Key('edit-title')),
        'Sunset walk',
      );
      await tester.enterText(
        find.byKey(const Key('edit-description')),
        'Golden hour',
      );
      await tester.enterText(
        find.byKey(const Key('edit-location')),
        'Noordwijk',
      );
      await tester.enterText(find.byKey(const Key('edit-latitude')), '52.25');
      await tester.enterText(find.byKey(const Key('edit-longitude')), '4.44');
      await tester.enterText(
        find.byKey(const Key('edit-tags')),
        'beach, sun, beach, dusk',
      );
      await tester.pump();

      expect(find.text('52.25000° N, 4.44000° E'), findsOneWidget);

      await tester.tap(find.byKey(const Key('edit-save')));
      await tester.pumpAndSettle();

      final saved = harness.events.saved;
      expect(saved, isNotNull);
      expect(saved!.id, 42);
      expect(saved.title, 'Sunset walk');
      expect(saved.description, 'Golden hour');
      expect(saved.location, 'Noordwijk');
      expect(saved.date, '2026-07-04');
      expect(saved.latitude, closeTo(52.25, 1e-9));
      expect(saved.longitude, closeTo(4.44, 1e-9));
      expect(saved.tags, 'beach, sun, dusk');
      // Untouched fields are carried through the update payload.
      expect(saved.isPublic, isTrue);
      expect(saved.isFavorite, isTrue);
      expect(saved.mediaUrl, '/media/ab/hash.jpg');
      expect(saved.thumbnail, '/media/ab/thumb.jpg');
      expect(saved.mediaCaption, 'Sunny');
      expect(saved.mediaType, 'image');
      expect(saved.sortOrder, 3);
      expect(saved.startTime, '09:00');
      expect(saved.endTime, '11:00');
      expect(saved.recurring, 'yearly');
      expect(saved.weatherData, '{"temp":21}');
      expect(saved.userId, 7);
      expect(saved.revealAt, '2099-01-01T00:00:00Z');
      expect(saved.revealedAt, '2099-01-02T00:00:00Z');
      expect(saved.personIds, [3]);
      expect(saved.people.single.name, 'Ada');

      final json = saved.toJson();
      expect(json['thumbnail'], '/media/ab/thumb.jpg');
      expect(json['media_caption'], 'Sunny');
      expect(json['is_public'], isTrue);
      expect(json['is_favorite'], isTrue);
      expect(json['sort_order'], 3);

      // Returned to the host screen with confirmation feedback.
      expect(find.text('Open edit'), findsOneWidget);
      expect(find.text('Memory updated'), findsOneWidget);
    },
  );

  testWidgets('clearing GPS sends null coordinates', (tester) async {
    final harness = await _pumpEditScreen(tester);

    await tester.ensureVisible(find.byKey(const Key('edit-clear-location')));
    await tester.tap(find.byKey(const Key('edit-clear-location')));
    await tester.pump();

    expect(_fieldText(tester, 'edit-latitude'), isEmpty);
    expect(_fieldText(tester, 'edit-longitude'), isEmpty);
    expect(find.text('No GPS coordinates attached'), findsOneWidget);

    await tester.tap(find.byKey(const Key('edit-save')));
    await tester.pumpAndSettle();

    final saved = harness.events.saved;
    expect(saved, isNotNull);
    expect(saved!.latitude, isNull);
    expect(saved.longitude, isNull);
    expect(saved.toJson()['latitude'], isNull);
    expect(saved.toJson()['longitude'], isNull);
    expect(saved.hasGeo, isFalse);
  });

  testWidgets('invalid coordinates block saving with a clear message', (
    tester,
  ) async {
    final harness = await _pumpEditScreen(tester);

    await tester.enterText(find.byKey(const Key('edit-latitude')), '95');
    await tester.enterText(find.byKey(const Key('edit-longitude')), '4');
    await tester.tap(find.byKey(const Key('edit-save')));
    await tester.pump();

    expect(find.text('Latitude must be between -90 and 90.'), findsOneWidget);
    expect(harness.events.saved, isNull);

    await tester.enterText(find.byKey(const Key('edit-longitude')), '');
    await tester.tap(find.byKey(const Key('edit-save')));
    await tester.pump();

    expect(
      find.text('Enter both latitude and longitude, or clear both.'),
      findsOneWidget,
    );
    expect(harness.events.saved, isNull);
  });

  testWidgets('editing people updates the saved person ids', (tester) async {
    final harness = await _pumpEditScreen(tester);

    await tester.ensureVisible(find.byKey(const Key('edit-people-add')));
    await tester.tap(find.byKey(const Key('edit-people-add')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('people-sheet-done')), findsOneWidget);
    await tester.tap(find.byKey(const Key('person-option-7')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('people-sheet-done')));
    await tester.pumpAndSettle();

    expect(find.text('Grace'), findsOneWidget);

    await tester.tap(find.byKey(const Key('edit-save')));
    await tester.pumpAndSettle();

    final saved = harness.events.saved;
    expect(saved, isNotNull);
    expect(saved!.personIds, [3, 7]);
    expect(saved.personId, 3);
    expect(saved.people.map((person) => person.name), ['Ada', 'Grace']);
  });

  testWidgets('server errors are shown and keep the form open', (tester) async {
    final harness = await _pumpEditScreen(tester);
    harness.events.saveError = const ApiException(
      'You may only edit your own events',
      statusCode: 403,
    );

    await tester.tap(find.byKey(const Key('edit-save')));
    await tester.pumpAndSettle();

    expect(find.text('You may only edit your own events'), findsOneWidget);
    expect(find.byKey(const Key('edit-save')), findsOneWidget);
    expect(harness.events.saved, isNull);
  });

  testWidgets('EventCard menu opens the edit screen', (tester) async {
    tester.view.physicalSize = const Size(1000, 2000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          eventsRepositoryProvider.overrideWithValue(_FakeEventsRepository()),
          personsRepositoryProvider.overrideWithValue(
            _FakePersonsRepository(const [Person(id: 3, name: 'Ada')]),
          ),
          authControllerProvider.overrideWith(_FakeAuthController.new),
        ],
        child: MaterialApp(
          theme: TracesTheme.light(),
          home: const Scaffold(body: EventCard(event: _existingEvent)),
        ),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.byIcon(Icons.more_vert));
    await tester.pumpAndSettle();
    expect(find.text('Edit memory'), findsOneWidget);

    await tester.tap(find.text('Edit memory'));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('edit-title')), findsOneWidget);
    expect(_fieldText(tester, 'edit-title'), 'Beach day');
  });
}

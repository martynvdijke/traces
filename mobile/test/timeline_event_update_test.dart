import 'package:flutter_test/flutter_test.dart';
import 'package:traces/src/data/models/person.dart';
import 'package:traces/src/data/models/timeline_event.dart';

void main() {
  group('TimelineEvent update payload', () {
    test('decodes fields that the server update overwrites', () {
      final event = TimelineEvent.fromJson({
        'id': 42,
        'title': 'Beach day',
        'sort_order': 3,
        'is_public': true,
        'is_favorite': true,
        'thumbnail': '/media/ab/thumb.jpg',
        'media_caption': 'Sunny',
        'reveal_at': '2030-01-01T00:00:00Z',
        'revealed_at': '2030-01-02T00:00:00Z',
        'start_time': '09:00',
        'end_time': '11:00',
        'recurring': 'yearly',
        'weather_data': '{"temp":21}',
        'user_id': 7,
      });

      expect(event.sortOrder, 3);
      expect(event.isPublic, isTrue);
      expect(event.isFavorite, isTrue);
      expect(event.thumbnail, '/media/ab/thumb.jpg');
      expect(event.mediaCaption, 'Sunny');
      expect(event.revealAt, '2030-01-01T00:00:00Z');
      expect(event.revealedAt, '2030-01-02T00:00:00Z');
      expect(event.startTime, '09:00');
      expect(event.endTime, '11:00');
      expect(event.recurring, 'yearly');
      expect(event.weatherData, '{"temp":21}');
      expect(event.userId, 7);
    });

    test('toJson preserves every server-owned field on update', () {
      const event = TimelineEvent(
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
        personIds: [3, 7],
        latitude: 52.1082,
        longitude: 4.2734,
        recurring: 'yearly',
        weatherData: '{"temp":21}',
        userId: 7,
        revealAt: '2030-01-01T00:00:00Z',
        revealedAt: '2030-01-02T00:00:00Z',
      );

      final json = event.toJson();
      expect(json['id'], 42);
      expect(json['thumbnail'], '/media/ab/thumb.jpg');
      expect(json['media_caption'], 'Sunny');
      expect(json['sort_order'], 3);
      expect(json['is_public'], isTrue);
      expect(json['is_favorite'], isTrue);
      expect(json['reveal_at'], '2030-01-01T00:00:00Z');
      expect(json['revealed_at'], '2030-01-02T00:00:00Z');
      expect(json['start_time'], '09:00');
      expect(json['end_time'], '11:00');
      expect(json['recurring'], 'yearly');
      expect(json['weather_data'], '{"temp":21}');
      expect(json['user_id'], 7);
      expect(json['person_ids'], [3, 7]);
      expect(json['person_id'], 3);
      expect(json['latitude'], 52.1082);
      expect(json['longitude'], 4.2734);
    });

    test('copyWith clears coordinates explicitly', () {
      const event = TimelineEvent(
        id: 1,
        title: 'Here',
        latitude: 52.1,
        longitude: 4.2,
      );

      final cleared = event.copyWith(clearGeo: true);
      expect(cleared.hasGeo, isFalse);
      expect(cleared.latitude, isNull);
      expect(cleared.longitude, isNull);
      expect(cleared.toJson()['latitude'], isNull);
      expect(cleared.toJson()['longitude'], isNull);
      // Fields not being edited survive the copy.
      expect(cleared.id, 1);
      expect(cleared.title, 'Here');
    });

    test('copyWith clears people explicitly', () {
      const event = TimelineEvent(
        id: 1,
        personId: 3,
        personIds: [3, 7],
        people: [
          Person(id: 3, name: 'Ada'),
          Person(id: 7, name: 'Grace'),
        ],
        person: Person(id: 3, name: 'Ada'),
      );

      final cleared = event.copyWith(clearPeople: true, personIds: []);
      expect(cleared.personId, isNull);
      expect(cleared.person, isNull);
      expect(cleared.personIds, isEmpty);
      expect(cleared.people, isEmpty);
      expect(cleared.toJson()['person_id'], isNull);
      expect(cleared.toJson()['person_ids'], isEmpty);
    });
  });
}

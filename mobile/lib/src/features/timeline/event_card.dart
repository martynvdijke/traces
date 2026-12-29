import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/api/server_url.dart';
import '../../data/models/person.dart';
import '../../data/models/timeline_event.dart';
import '../../state/providers.dart';
import '../../utils/coordinates.dart';
import 'edit_event_screen.dart';
import 'save_timeline_picture.dart';

/// A single timeline memory, with media thumbnail and quick actions.
class EventCard extends ConsumerWidget {
  const EventCard({
    super.key,
    required this.event,
    this.onOpenMedia,
    this.onPersonTap,
  });

  final TimelineEvent event;
  final VoidCallback? onOpenMedia;
  final ValueChanged<Person>? onPersonTap;

  bool get _isImage => isPictureMediaType(event.mediaType);

  /// Everyone tagged on the event, including people from legacy payloads.
  List<Person> get _people {
    final seen = <int>{};
    return [
      for (final person in [
        ...event.people,
        if (event.person != null) event.person!,
      ])
        if (person.id > 0 && seen.add(person.id)) person,
    ];
  }

  /// Every tagged person id, de-duplicated across new and legacy fields.
  Set<int> get _personIds => {
    for (final id in event.personIds)
      if (id > 0) id,
    for (final person in _people) person.id,
  };

  void _invalidatePeople(WidgetRef ref) {
    for (final personId in _personIds) {
      ref.invalidate(personEventsProvider(personId));
    }
  }

  void _showMessage(BuildContext context, String message) {
    if (!context.mounted) return;
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(message)));
  }

  Future<void> _edit(BuildContext context, WidgetRef ref) async {
    await Navigator.of(context).push<TimelineEvent>(
      MaterialPageRoute<TimelineEvent>(
        builder: (_) => EditEventScreen(event: event),
      ),
    );
  }

  Future<void> _toggleFavorite(BuildContext context, WidgetRef ref) async {
    try {
      await ref.read(eventsRepositoryProvider).toggleFavorite(event.id);
      ref.invalidate(timelineProvider);
      ref.invalidate(compareProvider);
      _invalidatePeople(ref);
    } catch (error) {
      if (!context.mounted) return;
      _showMessage(context, 'Could not update favourite: $error');
    }
  }

  Future<void> _savePicture(BuildContext context, WidgetRef ref) async {
    final baseUrl = ref.read(authControllerProvider).serverUrl;
    try {
      await saveTimelinePicture(
        event: event,
        baseUrl: baseUrl,
        download: ref.read(mediaBytesDownloaderProvider),
        saveBytes: ref.read(galleryImageBytesSaverProvider),
      );
      if (!context.mounted) return;
      _showMessage(context, 'Picture saved to your device');
    } catch (error) {
      if (!context.mounted) return;
      _showMessage(context, 'Could not save picture: $error');
    }
  }

  Future<void> _delete(BuildContext context, WidgetRef ref) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Delete memory?'),
        content: Text('“${event.title}” will be moved to the trash.'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(context).pop(false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: Theme.of(context).colorScheme.error,
              foregroundColor: Theme.of(context).colorScheme.onError,
            ),
            onPressed: () => Navigator.of(context).pop(true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (confirmed != true) return;
    try {
      await ref.read(eventsRepositoryProvider).deleteEvent(event.id);
      invalidateEventData(ref);
    } catch (error) {
      if (!context.mounted) return;
      _showMessage(context, 'Could not delete memory: $error');
    }
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final baseUrl = ref.watch(authControllerProvider).serverUrl;
    final tags = event.tagList;
    final people = _people;
    final hasLocation = event.location.isNotEmpty;
    final locationLabel = hasLocation
        ? event.location
        : (event.hasGeo
              ? formatCoordinates(event.latitude!, event.longitude!)
              : '');

    return Card(
      clipBehavior: Clip.antiAlias,
      margin: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
      child: InkWell(
        onTap: event.hasMedia ? onOpenMedia : null,
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              if (event.hasMedia) ...[
                _Thumbnail(
                  imageUrl: _isImage
                      ? absoluteUrl(baseUrl, event.previewUrl)
                      : null,
                  icon: event.mediaType == 'video'
                      ? Icons.play_circle_outline
                      : Icons.audiotrack_outlined,
                ),
                const SizedBox(width: 12),
              ],
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        if (event.date.isNotEmpty) ...[
                          Icon(Icons.event, size: 14, color: scheme.outline),
                          const SizedBox(width: 4),
                          Text(
                            event.date,
                            style: theme.textTheme.labelSmall?.copyWith(
                              color: scheme.outline,
                            ),
                          ),
                        ],
                        const Spacer(),
                        if (event.isFavorite)
                          Icon(Icons.favorite, size: 16, color: scheme.error),
                        _Menu(
                          event: event,
                          onEdit: () => _edit(context, ref),
                          onSavePicture: event.hasMedia && _isImage
                              ? () => _savePicture(context, ref)
                              : null,
                          onToggleFavorite: () => _toggleFavorite(context, ref),
                          onDelete: () => _delete(context, ref),
                        ),
                      ],
                    ),
                    Text(
                      event.title,
                      style: theme.textTheme.titleMedium?.copyWith(
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                    if (event.description.isNotEmpty) ...[
                      const SizedBox(height: 2),
                      Text(
                        event.description,
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.bodySmall,
                      ),
                    ],
                    if (locationLabel.isNotEmpty) ...[
                      const SizedBox(height: 4),
                      Row(
                        children: [
                          Icon(
                            hasLocation
                                ? Icons.place_outlined
                                : Icons.my_location,
                            size: 14,
                            color: scheme.outline,
                          ),
                          const SizedBox(width: 4),
                          Expanded(
                            child: Text(
                              locationLabel,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: theme.textTheme.labelSmall?.copyWith(
                                color: scheme.outline,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ],
                    if (people.isNotEmpty || tags.isNotEmpty) ...[
                      const SizedBox(height: 8),
                      Wrap(
                        spacing: 6,
                        runSpacing: 4,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        children: [
                          for (final person in people)
                            _PersonChip(
                              person: person,
                              baseUrl: baseUrl,
                              onTap: onPersonTap == null
                                  ? null
                                  : () => onPersonTap!(person),
                            ),
                          for (final tag in tags.take(4)) _TagChip(label: tag),
                          if (tags.length > 4)
                            Text(
                              '+${tags.length - 4}',
                              style: theme.textTheme.labelSmall?.copyWith(
                                color: scheme.outline,
                              ),
                            ),
                        ],
                      ),
                    ],
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _Thumbnail extends StatelessWidget {
  const _Thumbnail({required this.imageUrl, required this.icon});

  final String? imageUrl;
  final IconData icon;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return ClipRRect(
      borderRadius: BorderRadius.circular(10),
      child: SizedBox(
        width: 68,
        height: 68,
        child: imageUrl == null
            ? Container(
                color: scheme.surfaceContainerHighest,
                child: Icon(icon, color: scheme.onSurfaceVariant),
              )
            : Image.network(
                imageUrl!,
                fit: BoxFit.cover,
                errorBuilder: (context, error, stack) => Container(
                  color: scheme.surfaceContainerHighest,
                  child: Icon(
                    Icons.image_not_supported_outlined,
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              ),
      ),
    );
  }
}

class _Menu extends StatelessWidget {
  const _Menu({
    required this.event,
    required this.onEdit,
    required this.onToggleFavorite,
    required this.onDelete,
    this.onSavePicture,
  });

  final TimelineEvent event;
  final VoidCallback onEdit;
  final VoidCallback? onSavePicture;
  final VoidCallback onToggleFavorite;
  final VoidCallback onDelete;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return PopupMenuButton<String>(
      icon: const Icon(Icons.more_vert, size: 20),
      iconSize: 20,
      padding: const EdgeInsets.all(4),
      tooltip: 'Memory options',
      onSelected: (value) {
        if (value == 'edit') onEdit();
        if (value == 'save-picture') onSavePicture?.call();
        if (value == 'favorite') onToggleFavorite();
        if (value == 'delete') onDelete();
      },
      itemBuilder: (context) => [
        PopupMenuItem<String>(
          key: Key('event-edit-${event.id}'),
          value: 'edit',
          child: const Row(
            children: [
              Icon(Icons.edit_outlined, size: 18),
              SizedBox(width: 12),
              Flexible(
                child: Text('Edit memory', overflow: TextOverflow.ellipsis),
              ),
            ],
          ),
        ),
        if (onSavePicture != null)
          PopupMenuItem<String>(
            key: Key('event-save-picture-${event.id}'),
            value: 'save-picture',
            child: const Row(
              children: [
                Icon(Icons.save_alt, size: 18),
                SizedBox(width: 12),
                Flexible(
                  child: Text(
                    'Save photo to device',
                    overflow: TextOverflow.ellipsis,
                  ),
                ),
              ],
            ),
          ),
        PopupMenuItem<String>(
          key: Key('event-favorite-${event.id}'),
          value: 'favorite',
          child: Row(
            children: [
              Icon(
                event.isFavorite
                    ? Icons.favorite_border
                    : Icons.favorite_outline,
                size: 18,
              ),
              const SizedBox(width: 12),
              Flexible(
                child: Text(
                  event.isFavorite
                      ? 'Remove from favourites'
                      : 'Add to favourites',
                  overflow: TextOverflow.ellipsis,
                ),
              ),
            ],
          ),
        ),
        PopupMenuItem<String>(
          key: Key('event-delete-${event.id}'),
          value: 'delete',
          child: Row(
            children: [
              Icon(Icons.delete_outline, size: 18, color: scheme.error),
              const SizedBox(width: 12),
              Flexible(
                child: Text(
                  'Delete',
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(color: scheme.error),
                ),
              ),
            ],
          ),
        ),
      ],
    );
  }
}

class _PersonChip extends StatelessWidget {
  const _PersonChip({required this.person, required this.baseUrl, this.onTap});

  final Person person;
  final String baseUrl;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final avatar = person.avatarUrl.isEmpty
        ? null
        : absoluteUrl(baseUrl, person.avatarUrl);
    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(20),
      child: Container(
        padding: const EdgeInsets.fromLTRB(2, 2, 8, 2),
        decoration: BoxDecoration(
          color: scheme.tertiaryContainer,
          borderRadius: BorderRadius.circular(20),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            CircleAvatar(
              radius: 9,
              backgroundColor: scheme.tertiary,
              backgroundImage: avatar == null ? null : NetworkImage(avatar),
              child: avatar == null
                  ? Text(
                      person.initial,
                      style: TextStyle(fontSize: 9, color: scheme.onTertiary),
                    )
                  : null,
            ),
            const SizedBox(width: 5),
            Text(
              person.name,
              style: Theme.of(context).textTheme.labelSmall
                  ?.copyWith(color: scheme.onTertiaryContainer),
            ),
          ],
        ),
      ),
    );
  }
}

class _TagChip extends StatelessWidget {
  const _TagChip({required this.label});

  final String label;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
      decoration: BoxDecoration(
        color: scheme.secondaryContainer,
        borderRadius: BorderRadius.circular(8),
      ),
      child: Text(
        label,
        style: Theme.of(context).textTheme.labelSmall
            ?.copyWith(color: scheme.onSecondaryContainer),
      ),
    );
  }
}

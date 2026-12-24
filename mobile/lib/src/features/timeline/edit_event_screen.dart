import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:intl/intl.dart';

import '../../data/api/api_exception.dart';
import '../../data/models/person.dart';
import '../../data/models/timeline_event.dart';
import '../../services/location_service.dart';
import '../../state/providers.dart';
import '../../utils/coordinates.dart';
import '../../widgets/people_picker.dart';
import '../../widgets/status_banner.dart';

/// Edit an existing memory: title, date, description, location, GPS, tags and
/// people. Saving sends the full event so server-owned fields are preserved.
class EditEventScreen extends ConsumerStatefulWidget {
  const EditEventScreen({super.key, required this.event});

  final TimelineEvent event;

  @override
  ConsumerState<EditEventScreen> createState() => _EditEventScreenState();
}

class _EditEventScreenState extends ConsumerState<EditEventScreen> {
  late final TextEditingController _title;
  late final TextEditingController _description;
  late final TextEditingController _location;
  late final TextEditingController _tags;
  late final TextEditingController _latitude;
  late final TextEditingController _longitude;

  late DateTime _date;
  late List<int> _personIds;

  bool _locating = false;
  bool _submitting = false;
  String? _error;
  String? _notice;

  @override
  void initState() {
    super.initState();
    final event = widget.event;
    _title = TextEditingController(text: event.title);
    _description = TextEditingController(text: event.description);
    _location = TextEditingController(text: event.location);
    _tags = TextEditingController(text: event.tagList.join(', '));
    _latitude = TextEditingController(text: _coordinateInput(event.latitude));
    _longitude = TextEditingController(text: _coordinateInput(event.longitude));
    _date = DateTime.tryParse(event.date.trim()) ?? DateTime.now();
    _personIds = _initialPersonIds(event);
  }

  @override
  void dispose() {
    _title.dispose();
    _description.dispose();
    _location.dispose();
    _tags.dispose();
    _latitude.dispose();
    _longitude.dispose();
    super.dispose();
  }

  static String _coordinateInput(double? value) {
    if (value == null) return '';
    if (value == 0) return '0';
    final fixed = value.toStringAsFixed(6);
    return fixed
        .replaceFirst(RegExp(r'0+$'), '')
        .replaceFirst(RegExp(r'\.$'), '');
  }

  static List<int> _initialPersonIds(TimelineEvent event) {
    final ids = <int>[];
    for (final id in [
      ...event.personIds,
      if (event.personId != null) event.personId!,
      ...event.people.map((person) => person.id),
    ]) {
      if (id > 0 && !ids.contains(id)) ids.add(id);
    }
    return ids;
  }

  Future<void> _pickDate() async {
    FocusScope.of(context).unfocus();
    final picked = await showDatePicker(
      context: context,
      initialDate: _date,
      firstDate: DateTime(1900),
      lastDate: DateTime.now().add(const Duration(days: 365)),
      helpText: 'Memory date',
    );
    if (picked != null && mounted) setState(() => _date = picked);
  }

  Future<void> _pickPeople() async {
    FocusScope.of(context).unfocus();
    final picked = await showPeoplePicker(
      context,
      ref,
      initial: _personIds,
      keyPrefix: 'edit',
    );
    if (picked != null && mounted) {
      setState(() => _personIds = picked);
    }
  }

  Future<void> _useCurrentLocation() async {
    FocusScope.of(context).unfocus();
    setState(() {
      _locating = true;
      _error = null;
      _notice = 'Locating…';
    });
    final outcome = await resolveCurrentLocation();
    if (!mounted) return;
    setState(() {
      _locating = false;
      if (outcome.hasFix) {
        _latitude.text = _coordinateInput(outcome.latitude);
        _longitude.text = _coordinateInput(outcome.longitude);
        _notice = outcome.message;
        _error = null;
      } else {
        _notice = null;
        _error = outcome.message;
      }
    });
  }

  void _clearCoordinates() {
    FocusScope.of(context).unfocus();
    setState(() {
      _latitude.clear();
      _longitude.clear();
      _error = null;
      _notice = 'GPS coordinates cleared';
    });
  }

  Future<void> _save() async {
    FocusScope.of(context).unfocus();
    final title = _title.text.trim();
    if (title.isEmpty) {
      setState(() {
        _error = 'Give this memory a title';
        _notice = null;
      });
      return;
    }
    final coordinates = parseCoordinatePair(_latitude.text, _longitude.text);
    if (coordinates.hasError) {
      setState(() {
        _error = coordinates.error;
        _notice = null;
      });
      return;
    }

    final base = widget.event;
    final loadedPersons = ref.read(personsProvider).value ?? const <Person>[];
    final byId = <int, Person>{
      for (final person in base.people)
        if (person.id > 0) person.id: person,
      if (base.person != null && base.person!.id > 0)
        base.person!.id: base.person!,
      for (final person in loadedPersons)
        if (person.id > 0) person.id: person,
    };
    final selectedPeople = [
      for (final id in _personIds)
        byId[id] ?? Person(id: id, name: 'Person $id'),
    ];

    final updated = base.copyWith(
      title: title,
      description: _description.text.trim(),
      date: DateFormat('yyyy-MM-dd').format(_date),
      location: _location.text.trim(),
      tags: _normalizeTags(_tags.text),
      latitude: coordinates.latitude,
      longitude: coordinates.longitude,
      clearGeo: coordinates.isEmpty,
      revealAt: _preservedRevealAt(base),
      personId: selectedPeople.isEmpty ? null : selectedPeople.first.id,
      personIds: _personIds,
      people: selectedPeople,
      person: selectedPeople.isEmpty ? null : selectedPeople.first,
      clearPeople: _personIds.isEmpty,
    );

    setState(() {
      _submitting = true;
      _error = null;
      _notice = 'Saving…';
    });

    try {
      final saved = await ref.read(eventsRepositoryProvider).saveEvent(updated);
      if (!mounted) return;
      ref.read(selectedYearProvider.notifier).select(_date.year);
      invalidateEventData(ref);
      ScaffoldMessenger.of(context)
        ..hideCurrentSnackBar()
        ..showSnackBar(const SnackBar(content: Text('Memory updated')));
      Navigator.of(context).pop(saved);
    } on ApiException catch (error) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _notice = null;
        _error = error.message;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _notice = null;
        _error = 'Could not save changes. Try again.';
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final baseUrl = ref.watch(authControllerProvider).serverUrl;
    final loadedPersons = ref.watch(personsProvider).value ?? const <Person>[];
    final persons = _mergePersons(loadedPersons, widget.event);
    final hasCoordinateText =
        _latitude.text.trim().isNotEmpty || _longitude.text.trim().isNotEmpty;
    final parsed = parseCoordinatePair(_latitude.text, _longitude.text);
    final coordinatePreview =
        !parsed.hasError && parsed.latitude != null && parsed.longitude != null
        ? formatCoordinates(parsed.latitude!, parsed.longitude!)
        : null;

    return Scaffold(
      appBar: AppBar(title: const Text('Edit memory')),
      body: SafeArea(
        top: false,
        child: ListView(
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 32),
          keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
          children: [
            TextField(
              key: const Key('edit-title'),
              controller: _title,
              enabled: !_submitting,
              textCapitalization: TextCapitalization.sentences,
              textInputAction: TextInputAction.next,
              decoration: const InputDecoration(
                labelText: 'Title',
                prefixIcon: Icon(Icons.title),
              ),
            ),
            const SizedBox(height: 12),
            TextField(
              key: const Key('edit-description'),
              controller: _description,
              enabled: !_submitting,
              minLines: 2,
              maxLines: 4,
              textCapitalization: TextCapitalization.sentences,
              decoration: const InputDecoration(
                labelText: 'Description',
                alignLabelWithHint: true,
              ),
            ),
            const SizedBox(height: 12),
            InkWell(
              key: const Key('edit-date'),
              borderRadius: BorderRadius.circular(12),
              onTap: _submitting ? null : _pickDate,
              child: InputDecorator(
                decoration: const InputDecoration(
                  labelText: 'Date',
                  prefixIcon: Icon(Icons.event_outlined),
                ),
                child: Row(
                  children: [
                    Expanded(child: Text(DateFormat.yMMMMd().format(_date))),
                    Icon(Icons.arrow_drop_down, color: scheme.onSurfaceVariant),
                  ],
                ),
              ),
            ),
            const SizedBox(height: 12),
            TextField(
              key: const Key('edit-location'),
              controller: _location,
              enabled: !_submitting,
              textCapitalization: TextCapitalization.words,
              decoration: const InputDecoration(
                labelText: 'Location',
                hintText: 'Where was this?',
                prefixIcon: Icon(Icons.place_outlined),
              ),
            ),
            const SizedBox(height: 12),
            Card(
              margin: EdgeInsets.zero,
              child: Padding(
                padding: const EdgeInsets.all(16),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        Icon(
                          Icons.my_location,
                          size: 18,
                          color: scheme.primary,
                        ),
                        const SizedBox(width: 8),
                        Text(
                          'GPS coordinates',
                          style: theme.textTheme.titleSmall,
                        ),
                      ],
                    ),
                    const SizedBox(height: 10),
                    Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Expanded(
                          child: TextField(
                            key: const Key('edit-latitude'),
                            controller: _latitude,
                            enabled: !_submitting && !_locating,
                            keyboardType: const TextInputType.numberWithOptions(
                              decimal: true,
                              signed: true,
                            ),
                            inputFormatters: [
                              FilteringTextInputFormatter.allow(
                                RegExp(r'[0-9.,\-]'),
                              ),
                            ],
                            onChanged: (_) => setState(() {}),
                            decoration: const InputDecoration(
                              labelText: 'Latitude',
                              hintText: '52.1082',
                            ),
                          ),
                        ),
                        const SizedBox(width: 12),
                        Expanded(
                          child: TextField(
                            key: const Key('edit-longitude'),
                            controller: _longitude,
                            enabled: !_submitting && !_locating,
                            keyboardType: const TextInputType.numberWithOptions(
                              decimal: true,
                              signed: true,
                            ),
                            inputFormatters: [
                              FilteringTextInputFormatter.allow(
                                RegExp(r'[0-9.,\-]'),
                              ),
                            ],
                            onChanged: (_) => setState(() {}),
                            decoration: const InputDecoration(
                              labelText: 'Longitude',
                              hintText: '4.2734',
                            ),
                          ),
                        ),
                      ],
                    ),
                    const SizedBox(height: 8),
                    Text(
                      coordinatePreview ?? 'No GPS coordinates attached',
                      key: const Key('edit-coordinate-preview'),
                      style: theme.textTheme.labelSmall?.copyWith(
                        color: coordinatePreview != null
                            ? scheme.primary
                            : scheme.outline,
                      ),
                    ),
                    const SizedBox(height: 12),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      children: [
                        FilledButton.tonalIcon(
                          key: const Key('edit-use-current-location'),
                          onPressed: _locating || _submitting
                              ? null
                              : _useCurrentLocation,
                          icon: _locating
                              ? const SizedBox(
                                  width: 16,
                                  height: 16,
                                  child: CircularProgressIndicator(
                                    strokeWidth: 2,
                                  ),
                                )
                              : const Icon(Icons.my_location, size: 18),
                          label: Text(
                            hasCoordinateText
                                ? 'Update from GPS'
                                : 'Use current location',
                          ),
                        ),
                        if (hasCoordinateText)
                          OutlinedButton.icon(
                            key: const Key('edit-clear-location'),
                            onPressed: _locating || _submitting
                                ? null
                                : _clearCoordinates,
                            icon: const Icon(
                              Icons.location_off_outlined,
                              size: 18,
                            ),
                            label: const Text('Clear GPS'),
                          ),
                      ],
                    ),
                    const SizedBox(height: 6),
                    Text(
                      'Decimal degrees; latitude -90 to 90, longitude -180 to 180.',
                      style: theme.textTheme.labelSmall?.copyWith(
                        color: scheme.outline,
                      ),
                    ),
                  ],
                ),
              ),
            ),
            const SizedBox(height: 12),
            TextField(
              key: const Key('edit-tags'),
              controller: _tags,
              enabled: !_submitting,
              decoration: const InputDecoration(
                labelText: 'Tags',
                hintText: 'summer, beach, family',
                helperText: 'Separate tags with commas',
                prefixIcon: Icon(Icons.sell_outlined),
              ),
            ),
            const SizedBox(height: 12),
            PeopleField(
              persons: persons,
              personIds: _personIds,
              baseUrl: baseUrl,
              enabled: !_submitting,
              keyPrefix: 'edit',
              onAdd: _pickPeople,
              onRemove: (personId) => setState(
                () => _personIds = [
                  for (final id in _personIds)
                    if (id != personId) id,
                ],
              ),
              onClear: () => setState(() => _personIds = const []),
            ),
          ],
        ),
      ),
      bottomNavigationBar: DecoratedBox(
        decoration: BoxDecoration(
          color: scheme.surface,
          border: Border(
            top: BorderSide(
              color: scheme.outlineVariant.withValues(alpha: 0.5),
            ),
          ),
        ),
        child: SafeArea(
          top: false,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (_error != null) ...[
                  StatusBanner(message: _error!, isError: true),
                  const SizedBox(height: 8),
                ] else if (_notice != null) ...[
                  StatusBanner(message: _notice!),
                  const SizedBox(height: 8),
                ],
                SizedBox(
                  width: double.infinity,
                  child: FilledButton.icon(
                    key: const Key('edit-save'),
                    onPressed: _submitting ? null : _save,
                    icon: _submitting
                        ? const SizedBox(
                            width: 18,
                            height: 18,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const Icon(Icons.save_outlined),
                    label: Text(_submitting ? 'Saving…' : 'Save changes'),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

String _preservedRevealAt(TimelineEvent event) {
  final revealAt = event.revealAt.trim();
  if (revealAt.isEmpty) return '';
  final parsed = DateTime.tryParse(revealAt);
  if (parsed == null) return '';
  // Keep a still-sealed capsule sealed; an expired reveal_at is dropped so
  // the server can open it cleanly instead of rejecting a past timestamp.
  return parsed.isAfter(DateTime.now().toUtc()) ? revealAt : '';
}

String _normalizeTags(String raw) {
  final seen = <String>{};
  final tags = <String>[];
  for (final part in raw.split(',')) {
    final tag = part.trim();
    if (tag.isEmpty) continue;
    if (seen.add(tag.toLowerCase())) tags.add(tag);
  }
  return tags.join(', ');
}

List<Person> _mergePersons(List<Person> loaded, TimelineEvent event) {
  final byId = <int, Person>{};
  for (final person in event.people) {
    if (person.id > 0) byId[person.id] = person;
  }
  if (event.person != null && event.person!.id > 0) {
    byId.putIfAbsent(event.person!.id, () => event.person!);
  }
  for (final person in loaded) {
    if (person.id > 0) byId[person.id] = person;
  }
  return byId.values.toList(growable: false);
}

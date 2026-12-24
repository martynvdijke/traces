import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../data/api/server_url.dart';
import '../data/models/person.dart';
import '../state/providers.dart';
import 'async_value_view.dart';

/// Opens the multi-select people sheet and returns the chosen person ids.
Future<List<int>?> showPeoplePicker(
  BuildContext context,
  WidgetRef ref, {
  required List<int> initial,
  String keyPrefix = 'people',
}) {
  return showModalBottomSheet<List<int>>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    useSafeArea: true,
    builder: (_) => _PeoplePickerSheet(initial: initial, keyPrefix: keyPrefix),
  );
}

class _PeoplePickerSheet extends ConsumerStatefulWidget {
  const _PeoplePickerSheet({required this.initial, required this.keyPrefix});

  final List<int> initial;
  final String keyPrefix;

  @override
  ConsumerState<_PeoplePickerSheet> createState() => _PeoplePickerSheetState();
}

class _PeoplePickerSheetState extends ConsumerState<_PeoplePickerSheet> {
  late final Set<int> _selected;
  final TextEditingController _search = TextEditingController();

  @override
  void initState() {
    super.initState();
    _selected = <int>{...widget.initial};
  }

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final asyncPersons = ref.watch(personsProvider);
    final baseUrl = ref.watch(authControllerProvider).serverUrl;

    return SizedBox(
      height: MediaQuery.sizeOf(context).height * 0.72,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 8, 8),
            child: Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text('People', style: theme.textTheme.titleLarge),
                      Text(
                        _selected.isEmpty
                            ? 'Tag everyone who was there'
                            : '${_selected.length} selected',
                        style: theme.textTheme.bodySmall?.copyWith(
                          color: theme.colorScheme.onSurfaceVariant,
                        ),
                      ),
                    ],
                  ),
                ),
                TextButton(
                  key: const Key('people-sheet-clear'),
                  onPressed: _selected.isEmpty
                      ? null
                      : () => setState(_selected.clear),
                  child: const Text('Clear'),
                ),
              ],
            ),
          ),
          const Divider(height: 1),
          Expanded(
            child: asyncPersons.when(
              loading: () => const Center(child: CircularProgressIndicator()),
              error: (error, stack) => ErrorRetryView(
                message: 'Could not load people: $error',
                onRetry: () => ref.refresh(personsProvider.future),
              ),
              data: (persons) => _buildList(context, persons, baseUrl),
            ),
          ),
          const Divider(height: 1),
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 8, 12, 8),
            child: Row(
              children: [
                TextButton(
                  onPressed: () => Navigator.of(context).pop(),
                  child: const Text('Cancel'),
                ),
                const Spacer(),
                FilledButton(
                  key: const Key('people-sheet-done'),
                  onPressed: () =>
                      Navigator.of(context)
                          .pop(_selected.toList(growable: false)),
                  child: const Text('Done'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _buildList(
    BuildContext context,
    List<Person> persons,
    String baseUrl,
  ) {
    final theme = Theme.of(context);
    final query = _search.text.trim().toLowerCase();
    final visible = query.isEmpty
        ? persons
        : persons
              .where((person) => person.name.toLowerCase().contains(query))
              .toList(growable: false);

    return Column(
      children: [
        if (persons.length > 6)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 10, 16, 4),
            child: TextField(
              key: const Key('people-sheet-search'),
              controller: _search,
              textInputAction: TextInputAction.search,
              onChanged: (_) => setState(() {}),
              decoration: const InputDecoration(
                isDense: true,
                hintText: 'Search people',
                prefixIcon: Icon(Icons.search, size: 20),
              ),
            ),
          ),
        Expanded(
          child: persons.isEmpty
              ? Center(
                  child: Padding(
                    padding: const EdgeInsets.all(24),
                    child: Text(
                      'No people yet. Add people on the server to tag them '
                      'here.',
                      textAlign: TextAlign.center,
                      style: theme.textTheme.bodyMedium,
                    ),
                  ),
                )
              : visible.isEmpty
              ? Center(
                  child: Padding(
                    padding: const EdgeInsets.all(24),
                    child: Text(
                      'No people match “${_search.text.trim()}”.',
                      textAlign: TextAlign.center,
                      style: theme.textTheme.bodyMedium,
                    ),
                  ),
                )
              : ListView.builder(
                  padding: const EdgeInsets.symmetric(vertical: 4),
                  itemCount: visible.length,
                  itemBuilder: (context, index) {
                    final person = visible[index];
                    final checked = _selected.contains(person.id);
                    return CheckboxListTile(
                      key: Key('person-option-${person.id}'),
                      value: checked,
                      onChanged: (value) => setState(() {
                        if (value ?? false) {
                          _selected.add(person.id);
                        } else {
                          _selected.remove(person.id);
                        }
                      }),
                      title: Text(person.name),
                      subtitle: person.eventCount == null
                          ? null
                          : Text(
                              '${person.eventCount} '
                              '${person.eventCount == 1 ? 'memory' : 'memories'}',
                            ),
                      secondary: PersonAvatar(person: person, baseUrl: baseUrl),
                      controlAffinity: ListTileControlAffinity.trailing,
                      contentPadding: const EdgeInsets.fromLTRB(20, 0, 12, 0),
                    );
                  },
                ),
        ),
      ],
    );
  }
}

/// Multi-person selector: dismissible chips plus a sheet with a checklist.
class PeopleField extends StatelessWidget {
  const PeopleField({
    super.key,
    required this.persons,
    required this.personIds,
    required this.baseUrl,
    this.enabled = true,
    required this.onAdd,
    required this.onRemove,
    required this.onClear,
    this.keyPrefix = 'capture',
  });

  final List<Person> persons;
  final List<int> personIds;
  final String baseUrl;
  final bool enabled;
  final VoidCallback onAdd;
  final ValueChanged<int> onRemove;
  final VoidCallback onClear;
  final String keyPrefix;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final byId = {for (final person in persons) person.id: person};
    final selected = [
      for (final id in personIds)
        byId[id] ?? Person(id: id, name: 'Person $id'),
    ];

    return InputDecorator(
      decoration: const InputDecoration(
        labelText: 'People',
        prefixIcon: Icon(Icons.group_outlined),
      ),
      child: selected.isEmpty
          ? Align(
              alignment: Alignment.centerLeft,
              child: TextButton.icon(
                key: Key('$keyPrefix-people-add'),
                onPressed: enabled ? onAdd : null,
                icon: const Icon(Icons.person_add_alt_1, size: 18),
                label: const Text('Add people'),
                style: TextButton.styleFrom(
                  padding: const EdgeInsets.symmetric(horizontal: 8),
                  minimumSize: const Size(0, 36),
                  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                ),
              ),
            )
          : Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    for (final person in selected)
                      InputChip(
                        key: Key('$keyPrefix-person-${person.id}'),
                        avatar: PersonAvatar(
                          person: person,
                          baseUrl: baseUrl,
                          radius: 11,
                        ),
                        label: Text(person.name),
                        onDeleted: enabled ? () => onRemove(person.id) : null,
                        deleteButtonTooltipMessage: 'Remove ${person.name}',
                        visualDensity: VisualDensity.compact,
                      ),
                    ActionChip(
                      key: Key('$keyPrefix-people-add'),
                      avatar: const Icon(Icons.add, size: 16),
                      label: const Text('Add'),
                      onPressed: enabled ? onAdd : null,
                      visualDensity: VisualDensity.compact,
                    ),
                  ],
                ),
                const SizedBox(height: 2),
                TextButton.icon(
                  key: Key('$keyPrefix-people-clear'),
                  onPressed: enabled ? onClear : null,
                  icon: const Icon(Icons.clear_all, size: 16),
                  label: const Text('Clear all'),
                  style: TextButton.styleFrom(
                    padding: const EdgeInsets.symmetric(horizontal: 8),
                    minimumSize: const Size(0, 32),
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                    foregroundColor: scheme.onSurfaceVariant,
                  ),
                ),
              ],
            ),
    );
  }
}

/// Avatar that uses the person's uploaded image, custom colour, or initial.
class PersonAvatar extends StatelessWidget {
  const PersonAvatar({
    super.key,
    required this.person,
    required this.baseUrl,
    this.radius = 16,
  });

  final Person person;
  final String baseUrl;
  final double radius;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final avatarUrl = person.avatarUrl.isEmpty
        ? null
        : absoluteUrl(baseUrl, person.avatarUrl);
    final customColor = parseHexColor(person.color);
    final background = customColor ?? scheme.primaryContainer;
    final foreground = customColor == null
        ? scheme.onPrimaryContainer
        : ThemeData.estimateBrightnessForColor(customColor) == Brightness.dark
        ? Colors.white
        : Colors.black87;

    return CircleAvatar(
      radius: radius,
      backgroundColor: background,
      backgroundImage: avatarUrl == null ? null : NetworkImage(avatarUrl),
      child: avatarUrl == null
          ? Text(
              person.initial,
              style: TextStyle(fontSize: radius, color: foreground),
            )
          : null,
    );
  }
}

/// Parses `#rrggbb`, `rrggbb`, or short `#rgb` colour values.
Color? parseHexColor(String value) {
  var hex = value.trim();
  if (hex.startsWith('#')) hex = hex.substring(1);
  if (hex.length == 3) {
    hex = hex.split('').map((char) => '$char$char').join();
  }
  if (hex.length != 6) return null;
  final parsed = int.tryParse(hex, radix: 16);
  if (parsed == null) return null;
  return Color(0xFF000000 | parsed);
}

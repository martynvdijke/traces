export {};
declare const bootstrap: any;
declare const L: any;
import { escapeHtml, getMediaIcon, formatBytes } from "./shared/format.js";
import { ensureCSRF, csrfHeaders } from "./shared/api.js";
import { loadAnalytics } from "./shared/analytics.js";
import { LocationPicker, validateCoordinates, eventCoords, getCurrentPosition, reverseGeocode } from "./shared/location.js";
import { buildEventSavePayload } from "./shared/eventSave.js";

let events: any[] = [];
let persons: any[] = [];
let allPersons: any[] = [];
let filteredEvents: any[] = [];
let selectedEventPersonIds: number[] = [];
const eventModal = new bootstrap.Modal(document.getElementById('eventModal'));
const personModal = new bootstrap.Modal(document.getElementById('personModal'));
let locationPicker: LocationPicker | null = null;
let editingEvent: any = null;
let savingEvent = false;
let locatingEvent = false;
let searchTimeout: any = null;
let viewingPersonId: number | null = null;
let milestonePersonId: number | null = null;
let eventPhotoUrl = '';
let eventThumbnailUrl = '';
let locationSuggestion = '';
function setupDropZone(
  zone: HTMLElement | null,
  onDrop: (file: File) => void,
  inputId: string
): void {
  if (!zone) return;
  zone.addEventListener('dragenter', function (e) { e.preventDefault(); e.stopPropagation(); });
  zone.addEventListener('dragover', function (e) { e.preventDefault(); e.stopPropagation(); });
  zone.addEventListener('dragleave', function (e) { e.preventDefault(); e.stopPropagation(); });
  zone.addEventListener('drop', function (e) { e.preventDefault(); e.stopPropagation(); });

  zone.addEventListener('dragenter', function () {
    zone!.style.borderColor = 'var(--primary)';
    zone!.style.background = 'var(--primary-glow)';
  });
  zone.addEventListener('dragover', function () {
    zone!.style.borderColor = 'var(--primary)';
    zone!.style.background = 'var(--primary-glow)';
  });
  zone.addEventListener('dragleave', function () {
    zone!.style.borderColor = 'var(--border)';
    zone!.style.background = 'var(--bg)';
  });
  zone.addEventListener('drop', function (e) {
    zone!.style.borderColor = 'var(--border)';
    zone!.style.background = 'var(--bg)';
    const file = (e as DragEvent).dataTransfer!.files[0];
    if (!file) return;
    onDrop(file);
  });
  zone.addEventListener('click', function (e) {
    if (!(e.target as HTMLElement).closest('button')) {
      document.getElementById(inputId)!.click();
    }
  });
}

type AdminTheme = 'light' | 'dark';

function setAdminTheme(theme: AdminTheme): void {
  document.documentElement.setAttribute('data-theme', theme);
  localStorage.setItem('theme', theme);
  const btn = document.getElementById('admin-theme-toggle');
  if (btn) {
    btn.setAttribute('aria-pressed', theme === 'dark' ? 'true' : 'false');
    const icon = btn.querySelector('i');
    if (icon) icon.className = theme === 'dark' ? 'fa-solid fa-sun' : 'fa-solid fa-moon';
  }
}

function toggleAdminTheme(): void {
  const current = (document.documentElement.getAttribute('data-theme') || 'light') as AdminTheme;
  setAdminTheme(current === 'dark' ? 'light' : 'dark');
}

function initAdminTheme(): void {
  const current = (document.documentElement.getAttribute('data-theme') || 'light') as AdminTheme;
  setAdminTheme(current);
}

function showAdminToast(message: string, kind: 'success' | 'error' | 'info' = 'info'): void {
  const container = document.getElementById('admin-toast-container');
  if (!container) return;
  const toast = document.createElement('div');
  toast.className = 'app-toast app-toast-' + kind;
  toast.setAttribute('role', kind === 'error' ? 'alert' : 'status');
  const icon = document.createElement('i');
  icon.className = kind === 'error'
    ? 'fa-solid fa-triangle-exclamation'
    : kind === 'success'
      ? 'fa-solid fa-circle-check'
      : 'fa-solid fa-circle-info';
  icon.setAttribute('aria-hidden', 'true');
  const text = document.createElement('span');
  text.className = 'app-toast-msg';
  text.textContent = message;
  const close = document.createElement('button');
  close.type = 'button';
  close.className = 'app-toast-close';
  close.setAttribute('aria-label', 'Dismiss notification');
  close.innerHTML = '<i class="fa-solid fa-xmark" aria-hidden="true"></i>';
  close.addEventListener('click', () => toast.remove());
  toast.appendChild(icon);
  toast.appendChild(text);
  toast.appendChild(close);
  container.appendChild(toast);
  window.setTimeout(() => toast.remove(), kind === 'error' ? 8000 : 4500);
}

async function init(): Promise<void> {
  initAdminTheme();
  await ensureCSRF();
  populateYearFilter();
  await loadEvents();
  await loadPersons();
  loadTags();
  initAutocomplete('event-location', 'location-autocomplete', 'location');
  initTagAutocomplete();
  loadGotifyConfig();
  loadPushConfig();
  loadMemoriesConfig();
  loadEmailConfig();
  loadMemories();
  loadUsers();
  loadOllamaConfig();
  loadImmichConfig();
  loadBGGConfig();
  loadUmamiConfig();
  loadAnalytics();
  loadBackups();
  loadBackupConfig();
  loadTemplates();
  loadCollections();
  populateTemplatePersonSelect();
  populateTemplateUserSelect();
  updateCollectionEventSelect();

  document.getElementById('integrations-tab')?.addEventListener('shown.bs.tab', () => {
    loadImmichMemories();
  });
  document.getElementById('trash-tab')?.addEventListener('shown.bs.tab', () => {
    loadTrash();
  });

  initLogViewer();
  initAuditViewer();
}

function populateYearFilter(): void {
  const select = document.getElementById('filter-year') as HTMLSelectElement;
  if (!select) return;
  const y = new Date().getFullYear();
  for (let i = y + 1; i >= y - 10; i--) {
    const opt = document.createElement('option');
    opt.value = String(i);
    opt.textContent = String(i);
    if (i === y) opt.selected = true;
    select.appendChild(opt);
  }
}

function debouncedSearch(): void {
  clearTimeout(searchTimeout);
  searchTimeout = setTimeout(applyFilters, 300);
}

async function filterByCollection(): Promise<void> {
  const colId = (document.getElementById('filter-collection') as HTMLSelectElement).value;
  if (!colId) {
    await loadEvents();
    return;
  }
  try {
    const res = await fetch('/api/collections/' + colId + '/events');
    filteredEvents = await res.json();
    renderEventList();
  } catch (e) { console.error('Failed to filter by collection', e); }
}

function applyFilters(): void {
  const q = (document.getElementById('event-search') as HTMLInputElement).value.toLowerCase();
  const personId = (document.getElementById('filter-person') as HTMLSelectElement).value;
  const mediaType = (document.getElementById('filter-media') as HTMLSelectElement).value;
  const year = (document.getElementById('filter-year') as HTMLSelectElement).value;

  filteredEvents = events.filter((e: any) => {
    const people = getEventPeople(e);
    const personNames = people.map((p: any) => (p.name || '').toLowerCase());
    if (q && !e.title.toLowerCase().includes(q) && !e.description.toLowerCase().includes(q) && !e.location.toLowerCase().includes(q) && !personNames.some(n => n.includes(q))) return false;
    if (personId && !people.some((p: any) => String(p.id) === personId) && String(e.person_id || '') !== personId) return false;
    if (mediaType && e.media_type !== mediaType) return false;
    if (year && e.date.slice(0, 4) !== year) return false;
    return true;
  });
  renderEventList();
  const icsLink = document.getElementById('admin-ics-download') as HTMLAnchorElement;
  if (icsLink) icsLink.href = '/api/events/ics' + (year ? '?year=' + year : '');
}

async function loadEvents(): Promise<void> {
  try {
    const res = await fetch('/api/events/full');
    events = await res.json();
    filteredEvents = [...events];
    renderEventList();
    updateCollectionEventSelect();
    loadCapsuleNote();
  } catch (e) { console.error('Failed to load events', e); }
}

async function loadPersons(): Promise<void> {
  try {
    const res = await fetch('/api/persons');
    allPersons = persons = await res.json();
    renderPersonList();
    updatePersonSelect();
    updateFilterPerson();
  } catch (e) { console.error('Failed to load persons', e); }
}

function getPersonName(id: number): string {
  const p = allPersons.find((p: any) => p.id === id);
  return p ? p.name : '';
}

function getPerson(id: number): any {
  return allPersons.find((p: any) => p.id === id);
}

/** Resolve every person linked to an event, newest contract first, legacy last. */
function getEventPeople(event: any): any[] {
  if (!event) return [];
  if (Array.isArray(event.people) && event.people.length) return event.people;

  const legacy: any = event.person && event.person.id ? event.person : null;
  const ids: number[] = Array.isArray(event.person_ids) && event.person_ids.length
    ? event.person_ids
    : (event.person_id ? [event.person_id] : []);

  if (ids.length) {
    return ids.map((id: number) => {
      if (legacy && legacy.id === id) return legacy;
      return getPerson(id) || { id: id, name: getPersonName(id) || ('#' + id), color: '#B5452B' };
    });
  }
  return legacy ? [legacy] : [];
}

function personAvatarHtml(person: any, size: number = 22): string {
  const color = person.color || '#B5452B';
  if (person.avatar_url) {
    return '<img src="' + escapeHtml(person.avatar_url) + '" class="person-picker-avatar" style="width:' + size + 'px;height:' + size + 'px" alt="" loading="lazy">';
  }
  const initial = person.name ? escapeHtml(person.name.charAt(0).toUpperCase()) : '?';
  return '<span class="person-picker-avatar" style="background:' + escapeHtml(color) + ';width:' + size + 'px;height:' + size + 'px" aria-hidden="true">' + initial + '</span>';
}

function getUserAttribution(userId: any): string {
  if (!userId) return '';
  const u = adminUsers.find((u: any) => u.id === userId);
  if (!u) return '';
  return '<span class="d-inline-flex align-items-center gap-1 added-by"><span class="color-dot" style="background:' + (u.color || '#B5452B') + ';width:8px;height:8px"></span>' + escapeHtml(u.display_name || u.username) + '</span>';
}

function renderEventList(): void {
  const list = document.getElementById('event-list');
  if (!list) return;
  const data = filteredEvents.length ? filteredEvents : events;
  if (!data.length) {
    list.innerHTML = '<tr><td colspan="8" class="text-center text-muted py-4">No events found</td></tr>';
    return;
  }
  updateCollectionEventSelect();
  list.innerHTML = data.map((e: any) => {
    const people = getEventPeople(e);
    const peopleHtml = people.length
      ? '<div class="event-person-chips">' + people.map((person: any) =>
        '<span class="event-person-chip" title="' + escapeHtml(person.name) + '">' +
        '<span class="color-dot" style="background:' + escapeHtml(person.color || '#B5452B') + '"></span>' +
        '<span class="chip-name">' + escapeHtml(person.name) + '</span></span>'
      ).join('') + '</div>'
      : '<span class="text-muted">—</span>';
    const favIcon = e.is_favorite ? 'fa-solid fa-star text-warning' : 'fa-regular fa-star';
    const attribution = getUserAttribution(e.user_id);
    const safeTitle = escapeHtml(e.title);
    return `<tr class="animate-in ${e.is_favorite ? 'table-active' : ''}">
      <td class="ps-3 text-center"><input type="checkbox" class="event-select-cb" value="${e.id}" onchange="updateBatchButton()" aria-label="Select event: ${safeTitle}"></td>
      <td class="ps-1 fw-bold font-monospace" style="font-size:0.85rem">${e.date}</td>
      <td><div class="event-title-wrap"><span class="fw-medium event-title-text">${safeTitle}</span>${capsuleBadgeHtml(e)}</div>${attribution ? '<div class="text-muted small">' + attribution + '</div>' : ''}</td>
      <td>${e.location ? '<i class="fa-solid fa-location-dot me-1 text-muted" style="font-size:0.7rem"></i>' + escapeHtml(e.location) : '<span class="text-muted">—</span>'}${e.latitude !== undefined && e.latitude !== null && e.longitude !== undefined && e.longitude !== null ? ' <i class="fa-solid fa-map-pin ms-1 text-primary" style="font-size:0.7rem" title="Has a map pin"></i>' : ''}</td>
      <td>${peopleHtml}</td>
      <td>${e.media_url ? '<span class="media-type-badge ' + e.media_type + '"><i class="' + getMediaIcon(e.media_type) + ' me-1"></i>' + e.media_type + '</span>' : '<span class="text-muted">—</span>'}</td>
      <td class="text-center"><button type="button" class="event-fav-btn" onclick="toggleFav(${e.id})" title="${e.is_favorite ? 'Unfavorite' : 'Favorite'}" aria-label="${e.is_favorite ? 'Remove from favorites' : 'Add to favorites'}: ${safeTitle}" aria-pressed="${e.is_favorite ? 'true' : 'false'}"><i class="${favIcon}" aria-hidden="true"></i></button></td>
      <td class="text-end pe-3">
        <button type="button" class="btn btn-sm btn-outline-primary me-1" onclick="editEvent(${e.id})" title="Edit" aria-label="Edit event: ${safeTitle}"><i class="fa-solid fa-pen" aria-hidden="true"></i></button>
        <button type="button" class="btn btn-sm btn-outline-danger" onclick="deleteEvent(${e.id})" title="Delete" aria-label="Delete event: ${safeTitle}"><i class="fa-solid fa-trash" aria-hidden="true"></i></button>
      </td>
    </tr>`;
  }).join('');
}

/** Sealed capsules also say when they open; opened ones keep a quiet marker. */
function capsuleBadgeHtml(event: any): string {
  const revealAt = event && typeof event.reveal_at === 'string' ? event.reveal_at : '';
  const revealedAt = event && typeof event.revealed_at === 'string' ? event.revealed_at : '';
  const revealDate = revealAt ? new Date(revealAt) : null;

  if (revealDate && !isNaN(revealDate.getTime()) && revealDate.getTime() > Date.now()) {
    return '<span class="capsule-badge capsule-badge-sealed" title="Hidden until ' + escapeHtml(formatSealDateTime(revealDate)) + '">' +
      '<i class="fa-solid fa-lock" aria-hidden="true"></i>sealed until ' + escapeHtml(formatSealDay(revealDate)) + '</span>';
  }

  if (revealedAt) {
    const openedDate = new Date(revealedAt);
    const title = isNaN(openedDate.getTime()) ? 'This capsule has opened' : 'Opened ' + formatSealDateTime(openedDate);
    return '<span class="capsule-badge capsule-badge-opened" title="' + escapeHtml(title) + '">' +
      '<i class="fa-regular fa-hourglass-half" aria-hidden="true"></i>time capsule</span>';
  }

  return '';
}

function formatSealDay(date: Date): string {
  return date.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
}

function formatSealDateTime(date: Date): string {
  return date.toLocaleString('en-US', { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit' });
}

function renderPersonList(): void {
  const container = document.getElementById('person-list');
  if (!container) return;
  const q = ((document.getElementById('person-search') as HTMLInputElement).value || '').toLowerCase();
  const filtered = persons.filter((p: any) => !q || p.name.toLowerCase().includes(q));

  if (!filtered.length) {
    container.innerHTML = '<div class="col-12"><div class="empty-state"><i class="fa-solid fa-users"></i><p>No people found</p></div></div>';
    return;
  }
  container.innerHTML = filtered.map((p: any) => {
    const initial = p.name ? p.name[0].toUpperCase() : '?';
    const eventCount = p.event_count || 0;
    return `<div class="col-md-6 col-lg-4">
      <div class="person-card" onclick="showPersonEvents(${p.id})">
        ${p.avatar_url
        ? '<img src="' + p.avatar_url + '" class="person-avatar" alt="">'
        : '<div class="person-avatar-placeholder" style="background:' + (p.color || '#B5452B') + '">' + initial + '</div>'
      }
        <div class="person-info">
          <div class="name">${escapeHtml(p.name)}</div>
          <div class="meta">${p.bio ? escapeHtml(p.bio.substring(0, 50)) + (p.bio.length > 50 ? '...' : '') : ''}</div>
        </div>
        <div class="person-stats">
          <span class="count">${eventCount}</span>
          <span class="label">events</span>
        </div>
        <button class="btn btn-sm btn-outline-primary position-absolute" style="bottom:0.75rem;right:0.75rem" onclick="event.stopPropagation(); openMilestones(${p.id})" title="View life story milestones" aria-label="View milestones for ${escapeHtml(p.name)}"><i class="fa-solid fa-book me-1" aria-hidden="true"></i>Milestones</button>
      </div>
    </div>`;
  }).join('');
}

function updateEventPeopleCount(): void {
  const countEl = document.getElementById('event-people-count');
  if (!countEl) return;
  const n = selectedEventPersonIds.length;
  countEl.textContent = n === 0 ? 'None' : n + ' selected';
}

function renderEventPeoplePicker(): void {
  const list = document.getElementById('event-person');
  if (!list) return;
  const searchEl = document.getElementById('person-search-input') as HTMLInputElement | null;
  const q = (searchEl?.value || '').trim().toLowerCase();
  const selected = new Set(selectedEventPersonIds.map((id) => String(id)));
  const people = allPersons
    .filter((p: any) => !q || (p.name || '').toLowerCase().includes(q))
    .slice()
    .sort((a: any, b: any) => (a.name || '').localeCompare(b.name || ''));
  const empty = document.getElementById('event-people-empty');

  if (!people.length) {
    list.innerHTML = '';
    if (empty) {
      empty.hidden = false;
      empty.innerHTML = allPersons.length
        ? '<i class="fa-solid fa-magnifying-glass" aria-hidden="true"></i> No people match &ldquo;' + escapeHtml(q) + '&rdquo;.'
        : '<i class="fa-solid fa-user-slash" aria-hidden="true"></i> No people yet — add one below.';
    }
  } else {
    if (empty) empty.hidden = true;
    list.innerHTML = people.map((p: any) => {
      const checked = selected.has(String(p.id));
      const inputId = 'event-person-cb-' + p.id;
      return '<label class="person-picker-row' + (checked ? ' is-selected' : '') + '" for="' + inputId + '">' +
        '<input class="form-check-input" type="checkbox" id="' + inputId + '" value="' + p.id + '"' + (checked ? ' checked' : '') +
        ' onchange="toggleEventPerson(' + p.id + ', this.checked)">' +
        personAvatarHtml(p) +
        '<span class="person-picker-name" title="' + escapeHtml(p.name) + '">' + escapeHtml(p.name) + '</span>' +
        '<i class="fa-solid fa-check person-picker-check" aria-hidden="true"></i>' +
        '</label>';
    }).join('');
  }
  updateEventPeopleCount();
}

function updatePersonSelect(): void {
  renderEventPeoplePicker();
}

function setEventPeople(ids: number[]): void {
  const seen = new Set<number>();
  selectedEventPersonIds = [];
  ids.forEach((raw) => {
    const id = Number(raw);
    if (!id || seen.has(id)) return;
    seen.add(id);
    selectedEventPersonIds.push(id);
  });
  renderEventPeoplePicker();
}

function toggleEventPerson(id: number, checked: boolean): void {
  const numericId = Number(id);
  if (!numericId) return;
  if (checked) {
    if (!selectedEventPersonIds.includes(numericId)) selectedEventPersonIds.push(numericId);
  } else {
    selectedEventPersonIds = selectedEventPersonIds.filter((pid) => pid !== numericId);
  }
  const row = document.getElementById('event-person')?.querySelector('input[value="' + numericId + '"]')?.closest('.person-picker-row');
  if (row) row.classList.toggle('is-selected', checked);
  updateEventPeopleCount();
}

function clearEventPeople(): void {
  selectedEventPersonIds = [];
  renderEventPeoplePicker();
}

function updateFilterPerson(): void {
  const select = document.getElementById('filter-person') as HTMLSelectElement;
  if (!select) return;
  select.innerHTML = '<option value="">All Persons</option>' + allPersons.map((p: any) => `<option value="${p.id}">${escapeHtml(p.name)}</option>`).join('');
}

let personSearchTimeout: any = null;
async function filterPersonSelect(): Promise<void> {
  clearTimeout(personSearchTimeout);
  personSearchTimeout = setTimeout(() => {
    renderEventPeoplePicker();
  }, 120);
}

function ensureLocationPicker(): LocationPicker {
  if (locationPicker) return locationPicker;
  locationPicker = new LocationPicker({
    mapId: 'location-map',
    latInputId: 'event-latitude',
    lngInputId: 'event-longitude',
    hintId: 'event-location-hint',
    hintText: 'Click the map to drop a pin, drag it to adjust, or type coordinates.',
    onChange: () => {
      markFieldInvalid(document.getElementById('event-latitude'), false);
      markFieldInvalid(document.getElementById('event-longitude'), false);
    }
  });
  return locationPicker;
}

function showLocationPickerMessage(message: string, kind: 'muted' | 'error' | 'success' = 'muted'): void {
  locationPicker?.setHint(message, kind);
  const errorEl = document.getElementById('event-location-error');
  if (errorEl) {
    if (kind === 'error') {
      errorEl.textContent = message;
      errorEl.style.display = '';
    } else {
      errorEl.textContent = '';
      errorEl.style.display = 'none';
    }
  }
}

async function useMyLocation(): Promise<void> {
  if (locatingEvent) return;
  locatingEvent = true;
  const btn = document.getElementById('event-use-location-btn') as HTMLButtonElement | null;
  const orig = btn ? btn.innerHTML : '';
  if (btn) {
    btn.disabled = true;
    btn.innerHTML = '<i class="fa-solid fa-spinner fa-spin me-1" aria-hidden="true"></i>Locating…';
  }
  const picker = ensureLocationPicker();
  showLocationPickerMessage('Looking for your location…');
  try {
    const pos = await getCurrentPosition();
    picker.setCoords(pos.lat, pos.lng, { zoom: 14 });
    const locationInput = document.getElementById('event-location') as HTMLInputElement | null;
    if (locationInput && !locationInput.value.trim()) {
      const place = await reverseGeocode(pos.lat, pos.lng);
      if (place) locationInput.value = place;
    }
    showLocationPickerMessage('Pinned at your current location. Drag the pin to adjust.', 'success');
  } catch (err) {
    showLocationPickerMessage((err as Error).message || 'Could not determine your location.', 'error');
  } finally {
    locatingEvent = false;
    if (btn) {
      btn.disabled = false;
      btn.innerHTML = orig;
    }
  }
}

function clearEventLocation(): void {
  const picker = ensureLocationPicker();
  picker.clear();
  showLocationPickerMessage('Pin cleared. The place name is kept — clear it too if you like.', 'muted');
  const latInput = document.getElementById('event-latitude') as HTMLInputElement | null;
  if (latInput) latInput.focus();
}

function initAutocomplete(inputId: string, dropdownId: string, field: string): void {
  const input = document.getElementById(inputId) as HTMLInputElement;
  const dropdown = document.getElementById(dropdownId) as HTMLElement;
  let timeout: any, selectedIdx = -1, items: string[] = [];

  input.addEventListener('input', function () {
    clearTimeout(timeout);
    const q = this.value.trim();
    if (q.length < 1) { dropdown.classList.remove('show'); return; }
    timeout = setTimeout(async () => {
      try {
        const res = await fetch('/api/autocomplete?field=' + field + '&q=' + encodeURIComponent(q));
        items = await res.json();
        if (!items.length) { dropdown.classList.remove('show'); return; }
        selectedIdx = -1;
        dropdown.innerHTML = items.map((v, i) =>
          '<div class="autocomplete-item" data-index="' + i + '" onclick="selectAutocomplete(\'' + inputId + '\',\'' + dropdownId + '\',\'' + escapeHtml(v) + '\')"><i class="fa-solid fa-' + (field === 'location' ? 'location-dot' : field === 'tag' ? 'tag' : 'file') + '"></i>' + escapeHtml(v) + '</div>'
        ).join('');
        dropdown.classList.add('show');
      } catch (e) { dropdown.classList.remove('show'); }
    }, 200);
  });

  input.addEventListener('keydown', function (e) {
    const items = dropdown.querySelectorAll('.autocomplete-item');
    if (e.key === 'ArrowDown') { e.preventDefault(); selectedIdx = Math.min(selectedIdx + 1, items.length - 1); highlightItem(items, selectedIdx); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); selectedIdx = Math.max(selectedIdx - 1, 0); highlightItem(items, selectedIdx); }
                else if (e.key === 'Enter' && selectedIdx >= 0 && items[selectedIdx]) { e.preventDefault(); (items[selectedIdx] as HTMLElement).click(); }
    else if (e.key === 'Escape') { dropdown.classList.remove('show'); }
  });

  document.addEventListener('click', function (e) {
    if (!input.contains(e.target as Node) && !dropdown.contains(e.target as Node)) dropdown.classList.remove('show');
  });
}

function highlightItem(items: NodeListOf<Element>, idx: number): void {
  items.forEach((item, i) => item.classList.toggle('active', i === idx));
}

function selectAutocomplete(inputId: string, dropdownId: string, value: string): void {
  (document.getElementById(inputId) as HTMLInputElement).value = value;
  document.getElementById(dropdownId)!.classList.remove('show');
}

function showPersonEvents(personId: number): void {
  viewingPersonId = personId;
  const person = getPerson(personId);
  if (!person) return;

  document.getElementById('events-tab')!.click();

  (document.getElementById('event-search') as HTMLInputElement).value = '';
  (document.getElementById('filter-person') as HTMLSelectElement).value = String(personId);
  (document.getElementById('filter-media') as HTMLSelectElement).value = '';
  applyFilters();

  const list = document.getElementById('event-list');
  if (!list) return;
  const initial = person.name ? person.name[0].toUpperCase() : '?';
  list.insertAdjacentHTML('afterbegin', `
    <tr id="person-banner">
      <td colspan="8" class="p-0">
        <div class="person-detail-header animate-in">
          ${person.avatar_url
      ? '<img src="' + person.avatar_url + '" class="avatar-lg" alt="">'
      : '<div class="avatar-placeholder-lg" style="background:' + (person.color || '#B5452B') + '">' + initial + '</div>'
    }
          <div class="info">
            <h2>${escapeHtml(person.name)}</h2>
            <div class="sub">${person.bio || ''} ${person.birth_date ? '&middot; Born ' + person.birth_date : ''}</div>
          </div>
          <button class="close-btn" onclick="clearPersonFilter()"><i class="fa-solid fa-xmark"></i></button>
        </div>
      </td>
    </tr>
  `);
}

function clearPersonFilter(): void {
  viewingPersonId = null;
  (document.getElementById('filter-person') as HTMLSelectElement).value = '';
  applyFilters();
  const banner = document.getElementById('person-banner');
  if (banner) banner.remove();
}

function formatAge(years: number | null, months: number | null): string {
  if (years === null && months === null) return '';
  const parts: string[] = [];
  if (years !== null && years > 0) parts.push(String(years) + (years === 1 ? ' year' : ' years'));
  if (months !== null && months > 0) parts.push(String(months) + (months === 1 ? ' month' : ' months'));
  if (!parts.length) return 'newborn';
  return 'age ' + parts.join(' &middot; ');
}

async function openMilestones(personId: number): Promise<void> {
  milestonePersonId = personId;
  document.getElementById('milestones-tab')!.click();
  await loadMilestones();
}

function closeMilestones(): void {
  milestonePersonId = null;
  const empty = document.getElementById('milestones-empty');
  const content = document.getElementById('milestones-content');
  if (empty) empty.style.display = '';
  if (content) content.style.display = 'none';
}

async function loadMilestones(): Promise<void> {
  if (!milestonePersonId) return;
  const empty = document.getElementById('milestones-empty');
  const content = document.getElementById('milestones-content');
  try {
    const res = await fetch('/api/persons/' + milestonePersonId + '/events');
    if (!res.ok) throw new Error('HTTP ' + res.status);
    const data = await res.json();
    renderMilestones(data);
    if (empty) empty.style.display = 'none';
    if (content) content.style.display = '';
  } catch (e) {
    console.error('Failed to load milestones', e);
    if (empty) {
      empty.style.display = '';
      empty.innerHTML = '<i class="fa-solid fa-triangle-exclamation"></i><p>Failed to load milestones</p>';
    }
    if (content) content.style.display = 'none';
  }
}

function renderMilestones(data: any): void {
  const person = data.person || {};
  const events: any[] = data.events || [];
  const header = document.getElementById('milestones-header');
  const groupsEl = document.getElementById('milestones-groups');
  if (!header || !groupsEl) return;

  const initial = person.name ? person.name[0].toUpperCase() : '?';
  header.innerHTML = `
    ${person.avatar_url
      ? '<img src="' + person.avatar_url + '" class="avatar-lg" alt="">'
      : '<div class="avatar-placeholder-lg" style="background:' + (person.color || '#B5452B') + '">' + initial + '</div>'
    }
    <div class="info">
      <h2>${escapeHtml(person.name || '')}</h2>
      <div class="sub">${person.bio ? escapeHtml(person.bio) + ' ' : ''}${person.birth_date ? '&middot; Born ' + escapeHtml(person.birth_date) : ''}</div>
    </div>
    <button class="close-btn" onclick="closeMilestones()" aria-label="Close milestones"><i class="fa-solid fa-xmark"></i></button>
  `;

  if (!events.length) {
    groupsEl.innerHTML = '<div class="empty-state"><i class="fa-solid fa-seedling"></i><p>No milestones yet — add events linked to this person</p></div>';
    return;
  }

  // Group preserving server order (events arrive date-ascending).
  const groups: { name: string; items: any[] }[] = [];
  for (const ev of events) {
    const g = groups.find((x) => x.name === ev.group);
    if (g) g.items.push(ev);
    else groups.push({ name: ev.group, items: [ev] });
  }

  groupsEl.innerHTML = groups.map((g) => `
    <section class="milestone-group">
      <div class="milestone-group-title">${escapeHtml(g.name)} <span class="text-muted" style="font-size:0.8rem">(${g.items.length})</span></div>
      ${g.items.map(renderMilestoneCard).join('')}
    </section>
  `).join('');
}

function renderMilestoneCard(ev: any): string {
  const age = formatAge(ev.age_years ?? null, ev.age_months ?? null);
  const ageBadge = age ? `<span class="age-badge"><i class="fa-solid fa-cake-candles"></i>${age}</span>` : '';
  let thumb: string;
  if (ev.thumbnail || ev.media_url) {
    const src = ev.thumbnail || ev.media_url;
    thumb = `<img src="${src}" class="thumb" alt="" loading="lazy">`;
  } else {
    const icon = ev.media_url ? getMediaIcon(ev.media_type || '') : 'fa-solid fa-feather';
    thumb = `<div class="thumb-placeholder"><i class="${icon}"></i></div>`;
  }
  const metaBits: string[] = [];
  if (ev.location) metaBits.push('<i class="fa-solid fa-location-dot me-1"></i>' + escapeHtml(ev.location));
  if (ev.person && ev.person.name) metaBits.push('<span class="d-inline-flex align-items-center gap-1"><span class="color-dot" style="background:' + (ev.person.color || '#B5452B') + ';width:8px;height:8px"></span>' + escapeHtml(ev.person.name) + '</span>');
  const attribution = getUserAttribution(ev.user_id);
  if (attribution) metaBits.push(attribution);
  return `
    <div class="milestone-card animate-in">
      ${thumb}
      <div class="body">
        <div class="title-row">
          <span class="title">${escapeHtml(ev.title)}</span>
          ${ageBadge}
        </div>
        <div class="date">${escapeHtml(ev.date || '')}</div>
        ${ev.description ? '<div class="desc">' + escapeHtml(ev.description) + '</div>' : ''}
        ${metaBits.length ? '<div class="meta">' + metaBits.join(' <span>&middot;</span> ') + '</div>' : ''}
      </div>
    </div>
  `;
}

// ── Time capsule sealing (admin form) ──

const sealNoteDefault = 'Hidden until the reveal date. Sealed events are always private.';

const saveErrorCopy: Record<string, string> = {
  'reveal_at must be in the future': 'The reveal date must be in the future.',
  'reveal_at must be an RFC3339 timestamp': 'That reveal date could not be read. Pick it again.'
};

/** Turn a stored UTC timestamp into the local value a datetime-local input wants. */
function localDateTimeValue(isoValue: string): string {
  const date = new Date(isoValue);
  if (isNaN(date.getTime())) return '';
  const pad = (n: number): string => String(n).padStart(2, '0');
  return date.getFullYear() + '-' + pad(date.getMonth() + 1) + '-' + pad(date.getDate()) +
    'T' + pad(date.getHours()) + ':' + pad(date.getMinutes());
}

/** Turn a local datetime-local value into the UTC RFC3339 string the API expects. */
function revealAtFromLocal(value: string): string {
  const date = new Date(value);
  if (isNaN(date.getTime())) return '';
  return date.toISOString().slice(0, 19) + 'Z';
}

function setSealFields(enabled: boolean): void {
  const toggle = document.getElementById('event-seal') as HTMLInputElement | null;
  const fields = document.getElementById('event-seal-fields');
  if (toggle) toggle.checked = enabled;
  if (fields) fields.style.display = enabled ? '' : 'none';
}

function toggleSealFields(): void {
  const toggle = document.getElementById('event-seal') as HTMLInputElement | null;
  const enabled = !!(toggle && toggle.checked);
  setSealFields(enabled);
  if (!enabled) return;
  // A capsule usually looks a year ahead; start there and let it be changed.
  const input = document.getElementById('event-seal-at') as HTMLInputElement | null;
  if (input && !input.value) {
    const next = new Date();
    next.setFullYear(next.getFullYear() + 1);
    next.setHours(9, 0, 0, 0);
    input.value = localDateTimeValue(next.toISOString());
  }
}

function resetSealFields(): void {
  setSealFields(false);
  const input = document.getElementById('event-seal-at') as HTMLInputElement | null;
  if (input) input.value = '';
  const note = document.getElementById('event-seal-note');
  if (note) note.textContent = sealNoteDefault;
}

function showEventFormError(message: string): void {
  const el = document.getElementById('event-form-error');
  if (!el) return;
  el.textContent = message;
  el.style.display = '';
  el.scrollIntoView({ block: 'nearest' });
}

function hideEventFormError(): void {
  const el = document.getElementById('event-form-error');
  if (el) {
    el.textContent = '';
    el.style.display = 'none';
  }
  markFieldInvalid(document.getElementById('event-title'), false);
  markFieldInvalid(document.getElementById('event-seal-at'), false);
  markFieldInvalid(document.getElementById('event-latitude'), false);
  markFieldInvalid(document.getElementById('event-longitude'), false);
  const coordError = document.getElementById('event-location-error');
  if (coordError) {
    coordError.textContent = '';
    coordError.style.display = 'none';
  }
}

function markFieldInvalid(el: HTMLElement | null, invalid: boolean): void {
  if (el) el.classList.toggle('is-invalid', invalid);
}

/** Tell the admin how many sealed capsules this list cannot show. */
async function loadCapsuleNote(): Promise<void> {
  const note = document.getElementById('admin-capsules-note');
  if (!note) return;
  try {
    const res = await fetch('/api/capsules');
    if (!res.ok) { note.style.display = 'none'; return; }
    const data = await res.json() as { total?: number };
    const total = typeof data.total === 'number' ? data.total : 0;
    if (total <= 0) { note.style.display = 'none'; note.innerHTML = ''; return; }
    const plural = total !== 1;
    note.innerHTML = '<i class="fa-solid fa-lock" aria-hidden="true"></i>' +
      '<span>' + total + ' sealed ' + (plural ? 'capsules are' : 'capsule is') +
      ' hidden from this list until ' + (plural ? 'they open' : 'it opens') +
      '. ' + (plural ? 'They show' : 'It shows') + ' up in the Capsules tab on the timeline page.</span>';
    note.style.display = 'flex';
  } catch (_) {
    note.style.display = 'none';
  }
}

function openEventModal(event?: any): void {
  editingEvent = event || null;
  eventPhotoUrl = '';
  eventThumbnailUrl = '';
  (document.getElementById('event-form') as HTMLFormElement).reset();
  (document.getElementById('event-id') as HTMLInputElement).value = '0';
  document.getElementById('eventModalLabel')!.textContent = 'Add Event';
  selectedTags = [];
  renderTags();
  clearEventMedia();
  setEventPeople([]);
  resetSealFields();
  hideEventFormError();
  const picker = ensureLocationPicker();
  picker.resetHint();
  picker.ensureMap();
  picker.clear({ keepView: false });
  const saveBtn = document.getElementById('event-save-btn') as HTMLButtonElement | null;
  if (saveBtn) {
    saveBtn.disabled = false;
    saveBtn.innerHTML = '<i class="fa-solid fa-check me-1" aria-hidden="true"></i>Save Event';
  }

  if (event) {
    document.getElementById('eventModalLabel')!.textContent = 'Edit Event';
    (document.getElementById('event-id') as HTMLInputElement).value = event.id;
    (document.getElementById('event-title') as HTMLInputElement).value = event.title;
    (document.getElementById('event-desc') as HTMLTextAreaElement).value = event.description || '';
    (document.getElementById('event-date') as HTMLInputElement).value = event.date;
    (document.getElementById('event-start-time') as HTMLInputElement).value = event.start_time || '';
    (document.getElementById('event-end-time') as HTMLInputElement).value = event.end_time || '';
    (document.getElementById('event-location') as HTMLInputElement).value = event.location || '';
    const eventPeople: any[] = Array.isArray(event.people) ? event.people.filter((p: any) => p && p.id) : [];
    eventPeople.forEach((p: any) => {
      if (!allPersons.some((ap: any) => ap.id === p.id)) allPersons.push(p);
    });
    const preselectedIds: number[] = eventPeople.length
      ? eventPeople.map((p: any) => Number(p.id))
      : (Array.isArray(event.person_ids) && event.person_ids.length
        ? event.person_ids.map(Number)
        : (event.person_id ? [Number(event.person_id)] : []));
    setEventPeople(preselectedIds);
    (document.getElementById('event-media-type') as HTMLSelectElement).value = event.media_type || 'image';
    (document.getElementById('event-recurring') as HTMLSelectElement).value = event.recurring || '';
    (document.getElementById('event-user') as HTMLSelectElement).value = event.user_id || 0;
    document.getElementById('weather-display')!.textContent = '';
    delete (document.getElementById('weather-display') as any).dataset.weather;
    if (event.weather_data) {
      try {
        const weather = JSON.parse(event.weather_data);
        const weatherEl = document.getElementById('weather-display')!;
        weatherEl.innerHTML = '<i class="fa-solid fa-' + weather.icon + '"></i> ' + Math.round(weather.temperature) + '°C ' + weather.condition;
        (weatherEl as any).dataset.weather = event.weather_data;
      } catch (e) { }
    }
    (document.getElementById('event-tags-hidden') as HTMLInputElement).value = event.tags || '';
    selectedTags = event.tags ? event.tags.split(',').map((t: string) => t.trim()).filter((t: string) => t) : [];
    renderTags();
    if (event.media_url) {
      eventPhotoUrl = event.media_url;
      eventThumbnailUrl = event.thumbnail || '';
      (document.getElementById('event-media-type') as HTMLSelectElement).value = event.media_type || 'image';
      document.getElementById('event-upload-zone')!.style.display = 'none';
      document.getElementById('event-media-preview')!.style.display = 'block';
      document.getElementById('event-media-name')!.textContent = event.media_url;
      const img = document.getElementById('event-media-img') as HTMLImageElement;
      const video = document.getElementById('event-media-video') as HTMLVideoElement;
      const audio = document.getElementById('event-media-audio') as HTMLElement;
      img.style.display = 'none'; video.style.display = 'none'; audio.style.display = 'none';
      if (event.media_type === 'video') { video.src = event.media_url; video.style.display = ''; }
      else if (event.media_type === 'audio') { audio.style.display = ''; }
      else { img.src = eventPhotoUrl; img.style.display = ''; }
    } else {
      clearEventMedia();
    }
    picker.loadCoords(eventCoords(event));

    const revealAt = typeof event.reveal_at === 'string' ? event.reveal_at : '';
    const revealedAt = typeof event.revealed_at === 'string' ? event.revealed_at : '';
    if (revealAt) {
      const revealDate = new Date(revealAt);
      if (!isNaN(revealDate.getTime()) && revealDate.getTime() > Date.now()) {
        setSealFields(true);
        const sealInput = document.getElementById('event-seal-at') as HTMLInputElement | null;
        if (sealInput) sealInput.value = localDateTimeValue(revealAt);
      } else if (!isNaN(revealDate.getTime())) {
        const note = document.getElementById('event-seal-note');
        if (note) note.textContent = 'This capsule opened on ' + formatSealDateTime(revealDate) + '. Saving keeps the event visible.';
      }
    } else if (revealedAt) {
      const openedDate = new Date(revealedAt);
      if (!isNaN(openedDate.getTime())) {
        const note = document.getElementById('event-seal-note');
        if (note) note.textContent = 'This capsule opened on ' + formatSealDateTime(openedDate) + '. Saving keeps the event visible.';
      }
    }
  }
  eventModal.show();
  setTimeout(() => picker.invalidate(), 120);
}

function editEvent(id: number): void {
  const e = events.find((e: any) => e.id === id);
  if (e) openEventModal(e);
}

async function deleteEvent(id: number): Promise<void> {
  if (!confirm('Move this event to the trash?')) return;
  try {
    await ensureCSRF();
    const res = await fetch('/api/events?id=' + id, { method: 'DELETE', headers: csrfHeaders() });
    if (!res.ok) throw new Error('delete failed');
    if (viewingPersonId) clearPersonFilter();
    await loadEvents();
    showAdminToast('Event moved to trash.', 'success');
  } catch (_) {
    showAdminToast('Could not delete this event. Please try again.', 'error');
  }
}

document.getElementById('event-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  if (savingEvent) return;
  await ensureCSRF();
  hideEventFormError();
  const titleInput = document.getElementById('event-title') as HTMLInputElement | null;
  const title = (titleInput?.value || '').trim();
  if (!title) {
    markFieldInvalid(titleInput, true);
    showEventFormError('Title is required.');
    if (titleInput) titleInput.focus();
    return;
  }

  const sealToggle = document.getElementById('event-seal') as HTMLInputElement | null;
  const sealInput = document.getElementById('event-seal-at') as HTMLInputElement | null;
  const revealError = (message: string): void => {
    markFieldInvalid(sealInput, true);
    showEventFormError(message);
    if (sealInput) sealInput.focus();
  };
  let revealAt = '';
  if (sealToggle && sealToggle.checked) {
    const localValue = sealInput ? sealInput.value : '';
    if (!localValue) {
      revealError('Pick the date and time when this capsule should open.');
      return;
    }
    revealAt = revealAtFromLocal(localValue);
    if (!revealAt) {
      revealError('That reveal date could not be read. Pick it again.');
      return;
    }
    if (new Date(revealAt).getTime() <= Date.now()) {
      revealError('The reveal date must be in the future.');
      return;
    }
  }

  const latInput = document.getElementById('event-latitude') as HTMLInputElement | null;
  const lngInput = document.getElementById('event-longitude') as HTMLInputElement | null;
  const coordResult = validateCoordinates(latInput?.value || '', lngInput?.value || '');
  if (!coordResult.ok) {
    markFieldInvalid(latInput, true);
    markFieldInvalid(lngInput, true);
    const coordError = document.getElementById('event-location-error');
    if (coordError) {
      coordError.textContent = coordResult.error;
      coordError.style.display = '';
    }
    showEventFormError(coordResult.error);
    if (latInput?.value.trim()) lngInput?.focus();
    else latInput?.focus();
    return;
  }

  const weatherEl = document.getElementById('weather-display')!;
  const weatherData = (weatherEl as any).dataset.weather || '';
  const personIds = selectedEventPersonIds.slice();
  const mediaUrl = eventPhotoUrl || '';
  const mediaChanged = !editingEvent || (editingEvent.media_url || '') !== mediaUrl;
  const data = buildEventSavePayload(editingEvent, {
    id: parseInt((document.getElementById('event-id') as HTMLInputElement).value) || 0,
    title: title,
    description: (document.getElementById('event-desc') as HTMLTextAreaElement).value,
    date: (document.getElementById('event-date') as HTMLInputElement).value,
    start_time: (document.getElementById('event-start-time') as HTMLInputElement).value,
    end_time: (document.getElementById('event-end-time') as HTMLInputElement).value,
    location: (document.getElementById('event-location') as HTMLInputElement).value,
    person_ids: personIds,
    person_id: personIds.length ? personIds[0] : 0,
    media_type: (document.getElementById('event-media-type') as HTMLSelectElement).value,
    media_url: mediaUrl,
    thumbnail: eventThumbnailUrl || '',
    ...(mediaChanged ? { media_caption: '' } : {}),
    tags: (document.getElementById('event-tags-hidden') as HTMLInputElement).value,
    latitude: coordResult.lat,
    longitude: coordResult.lng,
    recurring: (document.getElementById('event-recurring') as HTMLSelectElement).value,
    user_id: parseInt((document.getElementById('event-user') as HTMLSelectElement).value) || 0,
    weather_data: weatherData,
    reveal_at: revealAt
  });

  savingEvent = true;
  const saveBtn = document.getElementById('event-save-btn') as HTMLButtonElement | null;
  const saveBtnHtml = saveBtn ? saveBtn.innerHTML : '';
  if (saveBtn) {
    saveBtn.disabled = true;
    saveBtn.innerHTML = '<i class="fa-solid fa-spinner fa-spin me-1" aria-hidden="true"></i>Saving…';
  }
  try {
    const res = await fetch('/api/events', {
      method: 'POST',
      headers: csrfHeaders('application/json'),
      body: JSON.stringify(data)
    });
    if (res.ok) {
      hideEventFormError();
      eventModal.hide();
      if (viewingPersonId) clearPersonFilter();
      await loadEvents();
      showAdminToast('Event saved.', 'success');
    } else {
      let message = 'Could not save the event.';
      try {
        const err = await res.json();
        const raw = err && err.error ? String(err.error) : '';
        if (raw) message = saveErrorCopy[raw] || raw;
      } catch (_) { }
      showEventFormError(message);
    }
  } catch (_) {
    showEventFormError('Could not reach the server. Check your connection and try again.');
  } finally {
    savingEvent = false;
    if (saveBtn) {
      saveBtn.disabled = false;
      saveBtn.innerHTML = saveBtnHtml;
    }
  }
});

document.getElementById('event-title')?.addEventListener('input', () => markFieldInvalid(document.getElementById('event-title'), false));
document.getElementById('event-seal-at')?.addEventListener('input', () => markFieldInvalid(document.getElementById('event-seal-at'), false));
for (const id of ['event-latitude', 'event-longitude']) {
  document.getElementById(id)?.addEventListener('input', () => {
    markFieldInvalid(document.getElementById('event-latitude'), false);
    markFieldInvalid(document.getElementById('event-longitude'), false);
    const coordError = document.getElementById('event-location-error');
    if (coordError) {
      coordError.textContent = '';
      coordError.style.display = 'none';
    }
  });
}
document.getElementById('eventModal')?.addEventListener('shown.bs.modal', () => {
  locationPicker?.invalidate();
  const title = document.getElementById('event-title') as HTMLInputElement | null;
  if (title) title.focus();
});

function openPersonModal(person?: any): void {
  (document.getElementById('person-form') as HTMLFormElement).reset();
  (document.getElementById('person-id') as HTMLInputElement).value = '0';
  (document.getElementById('person-color') as HTMLInputElement).value = '#B5452B';
  document.getElementById('personModalLabel')!.textContent = 'Add Person';
  clearPersonAvatar();

  if (person) {
    document.getElementById('personModalLabel')!.textContent = 'Edit Person';
    (document.getElementById('person-id') as HTMLInputElement).value = person.id;
    (document.getElementById('person-name') as HTMLInputElement).value = person.name;
    (document.getElementById('person-avatar') as HTMLInputElement).value = person.avatar_url || '';
    (document.getElementById('person-bio') as HTMLTextAreaElement).value = person.bio || '';
    (document.getElementById('person-birth') as HTMLInputElement).value = person.birth_date || '';
    (document.getElementById('person-color') as HTMLInputElement).value = person.color || '#B5452B';
    if (person.avatar_url) {
      (document.getElementById('person-avatar-img') as HTMLImageElement).src = person.avatar_url;
      document.getElementById('person-avatar-preview')!.style.display = 'block';
      document.getElementById('person-upload-zone')!.style.display = 'none';
    }
  }
  personModal.show();
}

setupDropZone(document.getElementById('person-upload-zone'), (file) => { uploadPersonAvatar(file); }, 'person-avatar-input');

document.getElementById('person-avatar-input')!.addEventListener('change', async function () {
  if ((this as HTMLInputElement).files![0]) await uploadPersonAvatar((this as HTMLInputElement).files![0]);
});

async function uploadPersonAvatar(file: File): Promise<void> {
  const result = document.getElementById('person-avatar-result')!;
  const preview = document.getElementById('person-avatar-preview')!;
  const img = document.getElementById('person-avatar-img') as HTMLImageElement;
  result.innerHTML = '<div class="text-center"><div class="spinner-border spinner-border-sm text-primary" role="status"></div> Uploading avatar...</div>';
  await ensureCSRF();
  const fd = new FormData();
  fd.append('image', file);
  fd.append('media_type', 'image');
  const res = await fetch('/api/upload', { method: 'POST', body: fd, headers: csrfHeaders() });
  const data = await res.json();
  if (res.ok) {
    (document.getElementById('person-avatar') as HTMLInputElement).value = data.url;
    img.src = data.thumbnail || data.url;
    preview.style.display = 'block';
    (document.getElementById('person-upload-zone') as HTMLElement).style.display = 'none';
    result.innerHTML = '';
  } else {
    result.innerHTML = '<div class="alert alert-danger py-1">Upload failed: ' + (data.error || '') + '</div>';
  }
}

function clearPersonAvatar(): void {
  (document.getElementById('person-avatar') as HTMLInputElement).value = '';
  document.getElementById('person-avatar-preview')!.style.display = 'none';
  (document.getElementById('person-avatar-img') as HTMLImageElement).src = '';
  (document.getElementById('person-avatar-input') as HTMLInputElement).value = '';
  document.getElementById('person-avatar-result')!.innerHTML = '';
  (document.getElementById('person-upload-zone') as HTMLElement).style.display = '';
}

async function deletePerson(id: number): Promise<void> {
  if (!confirm('Delete this person? Events linked will be unlinked.')) return;
  const res = await fetch('/api/persons?id=' + id, { method: 'DELETE', headers: csrfHeaders() });
  if (res.ok) {
    if (viewingPersonId === id) clearPersonFilter();
    await Promise.all([loadPersons(), loadEvents()]);
  } else alert('Failed to delete person');
}

document.getElementById('person-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    id: parseInt((document.getElementById('person-id') as HTMLInputElement).value) || 0,
    name: (document.getElementById('person-name') as HTMLInputElement).value,
    avatar_url: (document.getElementById('person-avatar') as HTMLInputElement).value,
    bio: (document.getElementById('person-bio') as HTMLTextAreaElement).value,
    birth_date: (document.getElementById('person-birth') as HTMLInputElement).value,
    color: (document.getElementById('person-color') as HTMLInputElement).value
  };
  const res = await fetch('/api/persons', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  if (res.ok) {
    personModal.hide();
    await Promise.all([loadPersons(), loadEvents()]);
  } else alert('Failed to save person');
});

function clearEventMedia(): void {
  eventPhotoUrl = '';
  eventThumbnailUrl = '';
  document.getElementById('event-media-preview')!.style.display = 'none';
  (document.getElementById('event-media-img') as HTMLImageElement).src = '';
  (document.getElementById('event-media-img') as HTMLElement).style.display = 'none';
  (document.getElementById('event-media-video') as HTMLVideoElement).src = '';
  (document.getElementById('event-media-video') as HTMLElement).style.display = 'none';
  (document.getElementById('event-media-audio') as HTMLElement).style.display = 'none';
  document.getElementById('event-media-name')!.textContent = '';
  (document.getElementById('event-media-input') as HTMLInputElement).value = '';
  document.getElementById('event-media-result')!.innerHTML = '';
  document.getElementById('event-upload-zone')!.style.display = '';
  (document.getElementById('event-media-type') as HTMLSelectElement).value = 'image';
}

let inlinePersonSavedCallback: (() => void) | null = null;

function showInlinePersonForm(): void {
  (document.getElementById('inline-person-name') as HTMLInputElement).value = '';
  (document.getElementById('inline-person-color') as HTMLInputElement).value = '#B5452B';
  document.getElementById('inline-person-result')!.innerHTML = '';
  document.getElementById('inline-person-form')!.style.display = '';
  document.getElementById('inline-person-name')!.focus();
}

function hideInlinePersonForm(): void {
  document.getElementById('inline-person-form')!.style.display = 'none';
  document.getElementById('inline-person-result')!.innerHTML = '';
}

async function saveInlinePerson(): Promise<void> {
  const name = (document.getElementById('inline-person-name') as HTMLInputElement).value.trim();
  if (!name) { document.getElementById('inline-person-result')!.innerHTML = '<span class="text-danger">Name is required</span>'; return; }
  await ensureCSRF();
  const res = await fetch('/api/persons', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ id: 0, name: name, color: (document.getElementById('inline-person-color') as HTMLInputElement).value })
  });
  if (res.ok) {
    const person = await res.json();
    await loadPersons();
    if (person && person.id && !selectedEventPersonIds.includes(person.id)) {
      selectedEventPersonIds.push(person.id);
    }
    const searchEl = document.getElementById('person-search-input') as HTMLInputElement | null;
    if (searchEl) searchEl.value = '';
    renderEventPeoplePicker();
    hideInlinePersonForm();
  } else {
    const err = await res.json();
    document.getElementById('inline-person-result')!.innerHTML = '<span class="text-danger">Failed: ' + (err.error || '') + '</span>';
  }
}

let selectedTags: string[] = [];

function renderTags(): void {
  const container = document.getElementById('selected-tags');
  if (!container) return;
  container.innerHTML = selectedTags.map(t =>
    '<span class="badge bg-primary d-inline-flex align-items-center gap-1" style="cursor:pointer" onclick="removeTag(\'' + escapeHtml(t) + '\')">' + escapeHtml(t) + ' <i class="fa-solid fa-xmark"></i></span>'
  ).join('');
  (document.getElementById('event-tags-hidden') as HTMLInputElement).value = selectedTags.join(', ');
}

function addTag(tag: string): void {
  tag = tag.trim().replace(/,$/, '').trim();
  if (!tag || selectedTags.includes(tag)) return;
  selectedTags.push(tag);
  renderTags();
  (document.getElementById('event-tags') as HTMLInputElement).value = '';
  document.getElementById('tags-autocomplete')!.classList.remove('show');
}

function removeTag(tag: string): void {
  selectedTags = selectedTags.filter(t => t !== tag);
  renderTags();
}

function initTagAutocomplete(): void {
  const input = document.getElementById('event-tags') as HTMLInputElement;
  const dropdown = document.getElementById('tags-autocomplete') as HTMLElement;
  let timeout: any, selectedIdx = -1, items: string[] = [];

  input.addEventListener('input', function () {
    clearTimeout(timeout);
    const q = this.value.trim().replace(/,.*$/, '');
    if (q.length < 1) { dropdown.classList.remove('show'); return; }
    timeout = setTimeout(async () => {
      try {
        const res = await fetch('/api/autocomplete?field=tag&q=' + encodeURIComponent(q));
        items = await res.json();
        selectedIdx = -1;
        let html = items.filter((v: string) => !selectedTags.includes(v)).map((v: string, i: number) =>
          '<div class="autocomplete-item" data-index="' + i + '" onclick="addTag(\'' + escapeHtml(v) + '\');document.getElementById(\'event-tags\').focus()"><i class="fa-solid fa-tag"></i>' + escapeHtml(v) + '</div>'
        ).join('');
        html += '<div class="autocomplete-item text-success fw-bold" onclick="addTag(document.getElementById(\'event-tags\').value);document.getElementById(\'event-tags\').focus()"><i class="fa-solid fa-plus"></i> Add "' + escapeHtml(q) + '"</div>';
        dropdown.innerHTML = html;
        dropdown.classList.add('show');
      } catch (e) { dropdown.classList.remove('show'); }
    }, 200);
  });

  input.addEventListener('keydown', function (e) {
    if (e.key === 'Enter' || e.key === ',') {
      e.preventDefault();
      addTag(this.value);
    } else if (e.key === 'Backspace' && this.value === '' && selectedTags.length) {
      selectedTags.pop();
      renderTags();
    }
    const items = dropdown.querySelectorAll('.autocomplete-item');
    if (e.key === 'ArrowDown') { e.preventDefault(); selectedIdx = Math.min(selectedIdx + 1, items.length - 1); highlightItem(items, selectedIdx); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); selectedIdx = Math.max(selectedIdx - 1, 0); highlightItem(items, selectedIdx); }
                else if (e.key === 'Enter' && selectedIdx >= 0 && items[selectedIdx]) { e.preventDefault(); (items[selectedIdx] as HTMLElement).click(); }
    else if (e.key === 'Escape') { dropdown.classList.remove('show'); }
  });

  document.addEventListener('click', function (e) {
    if (!input.contains(e.target as Node) && !dropdown.contains(e.target as Node)) dropdown.classList.remove('show');
  });

  document.getElementById('add-tag-btn')!.addEventListener('click', function () {
    addTag(input.value);
    input.focus();
  });
}

function updateUploadField(): void {
  const type = (document.getElementById('media-type') as HTMLSelectElement).value;
  const fi = document.getElementById('media-file') as HTMLInputElement;
  const cam = document.getElementById('camera-input') as HTMLInputElement;
  const camBtn = document.getElementById('camera-btn') as HTMLElement;
  if (type === 'video') { fi.accept = 'video/mp4,video/webm,video/quicktime'; cam.style.display = 'none'; camBtn.style.display = 'none'; }
  else if (type === 'audio') { fi.accept = 'audio/mp3,audio/wav,audio/ogg'; cam.style.display = 'none'; camBtn.style.display = 'none'; }
  else { fi.accept = 'image/*'; cam.accept = 'image/*'; cam.style.display = 'none'; camBtn.style.display = ''; }
  (document.getElementById('media-file') as HTMLInputElement).value = '';
  document.getElementById('upload-preview')!.style.display = 'none';
  document.getElementById('upload-result')!.innerHTML = '';
}

function showUploadPreview(file: File): void {
  const preview = document.getElementById('upload-preview')!;
  const img = document.getElementById('upload-preview-img') as HTMLImageElement;
  const name = document.getElementById('upload-preview-name')!;
  preview.style.display = 'block';
  name.textContent = file.name + ' (' + formatSize(file.size) + ')';
  if (file.type.startsWith('image/')) {
    const reader = new FileReader();
    reader.onload = e => { img.src = e.target!.result as string; };
    reader.readAsDataURL(file);
  } else {
    img.src = '';
  }
}

function openCamera(): void {
  const input = document.getElementById('camera-input') as HTMLInputElement;
  if (input) input.click();
}

setupDropZone(document.getElementById('upload-drop-zone'), (file) => {
  const dt = new DataTransfer();
  dt.items.add(file);
  (document.getElementById('media-file') as HTMLInputElement).files = dt.files;
  showUploadPreview(file);
}, 'media-file');

document.getElementById('media-file')!.addEventListener('change', function () {
  if ((this as HTMLInputElement).files![0]) showUploadPreview((this as HTMLInputElement).files![0]);
});

document.getElementById('camera-input')!.addEventListener('change', function () {
  if ((this as HTMLInputElement).files![0]) {
    const dt = new DataTransfer();
    dt.items.add((this as HTMLInputElement).files![0]);
    (document.getElementById('media-file') as HTMLInputElement).files = dt.files;
    showUploadPreview((this as HTMLInputElement).files![0]);
  }
});

document.getElementById('upload-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const type = (document.getElementById('media-type') as HTMLSelectElement).value;
  const fileInput = document.getElementById('media-file') as HTMLInputElement;
  if (!fileInput.files![0]) { alert('Select a file'); return; }
  await ensureCSRF();
  const fd = new FormData();
  fd.append(type, fileInput.files![0]);
  fd.append('media_type', type);
  const el = document.getElementById('upload-result')!;
  el.innerHTML = '<div class="text-center"><div class="spinner-border text-primary" role="status"></div><p class="mt-2">Uploading...</p></div>';
  const res = await fetch('/api/upload', { method: 'POST', body: fd, headers: csrfHeaders() });
  const data = await res.json();
  if (res.ok) {
    let html = '<div class="alert alert-success"><strong>Uploaded!</strong><br>URL: <code class="user-select-all">' + data.url + '</code>';
    if (data.thumbnail) html += '<br>Thumbnail: <code class="user-select-all">' + data.thumbnail + '</code>';
    html += '</div>';
    if (data.thumbnail) html += '<div class="text-center mt-2"><img src="' + data.thumbnail + '" class="img-fluid rounded shadow-sm" style="max-height:300px" alt="preview"></div>';
    el.innerHTML = html;
  } else el.innerHTML = '<div class="alert alert-danger">Upload failed: ' + (data.error || '') + '</div>';
});

setupDropZone(document.getElementById('event-upload-zone'), (file) => { uploadEventMedia(file); }, 'event-media-input');

document.getElementById('event-media-input')!.addEventListener('change', async function () {
  if ((this as HTMLInputElement).files![0]) await uploadEventMedia((this as HTMLInputElement).files![0]);
});

async function uploadEventMedia(file: File): Promise<void> {
  const result = document.getElementById('event-media-result')!;
  const preview = document.getElementById('event-media-preview')!;
  const img = document.getElementById('event-media-img') as HTMLImageElement;
  const video = document.getElementById('event-media-video') as HTMLVideoElement;
  const audio = document.getElementById('event-media-audio') as HTMLElement;
  const nameEl = document.getElementById('event-media-name')!;
  result.innerHTML = '<div class="text-center"><div class="spinner-border spinner-border-sm text-primary" role="status"></div> Uploading...</div>';
  await ensureCSRF();
  const fd = new FormData();
  let mediaType = 'image';
  if (file.type.startsWith('video/')) mediaType = 'video';
  else if (file.type.startsWith('audio/')) mediaType = 'audio';
  fd.append(mediaType, file);
  fd.append('media_type', mediaType);
  const res = await fetch('/api/upload', { method: 'POST', body: fd, headers: csrfHeaders() });
  const data = await res.json();
  if (res.ok) {
    eventPhotoUrl = data.url;
    eventThumbnailUrl = data.thumbnail || '';
    (document.getElementById('event-media-type') as HTMLSelectElement).value = mediaType;
    img.style.display = 'none';
    video.style.display = 'none';
    audio.style.display = 'none';
    if (mediaType === 'video') {
      video.src = data.url;
      video.style.display = '';
    } else if (mediaType === 'audio') {
      audio.style.display = '';
    } else {
      img.src = data.url;
      img.style.display = '';
    }
    nameEl.textContent = file.name;
    preview.style.display = 'block';
    (document.getElementById('event-upload-zone') as HTMLElement).style.display = 'none';
    const locationInput = document.getElementById('event-location') as HTMLInputElement;
    if (data.location_suggestion && !locationInput.value) {
      locationSuggestion = data.location_suggestion;
      result.innerHTML = '<div class="alert alert-info py-2 mb-1 d-flex justify-content-between align-items-center" role="alert">'
        + '<span class="small"><i class="fa-solid fa-location-dot me-1" aria-hidden="true"></i>Detected: <strong class="user-select-all">' + escapeHtml(data.location_suggestion) + '</strong></span>'
        + '<span class="ms-2 text-nowrap"><button type="button" class="btn btn-sm btn-primary me-1" onclick="applyLocationSuggestion()">Use</button>'
        + '<button type="button" class="btn btn-sm btn-outline-secondary" onclick="dismissLocationSuggestion()">Dismiss</button></span></div>';
    } else {
      result.innerHTML = '';
    }
  } else {
    result.innerHTML = '<div class="alert alert-danger py-1">Upload failed: ' + (data.error || '') + '</div>';
  }
}

function applyLocationSuggestion(): void {
  const input = document.getElementById('event-location') as HTMLInputElement;
  if (locationSuggestion && input) input.value = locationSuggestion;
  dismissLocationSuggestion();
}

function dismissLocationSuggestion(): void {
  locationSuggestion = '';
  const result = document.getElementById('event-media-result');
  if (result) result.innerHTML = '';
}

async function loadGotifyConfig(): Promise<void> {
  try {
    const res = await fetch('/api/gotify/config');
    const cfg = await res.json();
    (document.getElementById('gotify-url') as HTMLInputElement).value = cfg.url || '';
    const gotifyToken = document.getElementById('gotify-token') as HTMLInputElement;
    gotifyToken.value = '';
    if (cfg.token) gotifyToken.placeholder = '•••• configured — leave blank to keep';
    (document.getElementById('gotify-enabled') as HTMLInputElement).checked = cfg.enabled || false;
  } catch (e) { }
}

document.getElementById('gotify-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    url: (document.getElementById('gotify-url') as HTMLInputElement).value,
    token: (document.getElementById('gotify-token') as HTMLInputElement).value,
    enabled: (document.getElementById('gotify-enabled') as HTMLInputElement).checked
  };
  const res = await fetch('/api/gotify/config', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  const result = await res.json();
  document.getElementById('gotify-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">Gotify settings saved.</div>'
    : '<div class="alert alert-danger">Error: ' + (result.error || '') + '</div>';
});

async function testGotify(): Promise<void> {
  const el = document.getElementById('gotify-result')!;
  el.innerHTML = '<div class="alert alert-info">Sending test...</div>';
  await ensureCSRF();
  const res = await fetch('/api/gotify/test', { method: 'POST', headers: csrfHeaders() });
  const data = await res.json();
  el.innerHTML = res.ok
    ? '<div class="alert alert-success">Test notification sent!</div>'
    : '<div class="alert alert-danger">Error: ' + (data.error || '') + '</div>';
}

async function loadPushConfig(): Promise<void> {
  try {
    const res = await fetch('/api/push/settings');
    const cfg = await res.json();
    (document.getElementById('push-project-id') as HTMLInputElement).value = cfg.project_id || '';
    (document.getElementById('push-api-key') as HTMLInputElement).value = cfg.api_key || '';
    (document.getElementById('push-app-id') as HTMLInputElement).value = cfg.app_id || '';
    (document.getElementById('push-sender-id') as HTMLInputElement).value = cfg.messaging_sender_id || '';
    const serviceAccount = document.getElementById('push-service-account') as HTMLTextAreaElement;
    serviceAccount.value = '';
    if (cfg.service_account_json) {
      serviceAccount.placeholder = '•••• configured — leave blank to keep the stored key';
    }
    (document.getElementById('push-enabled') as HTMLInputElement).checked = cfg.enabled || false;
  } catch (e) { }
}

document.getElementById('push-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    project_id: (document.getElementById('push-project-id') as HTMLInputElement).value.trim(),
    api_key: (document.getElementById('push-api-key') as HTMLInputElement).value.trim(),
    app_id: (document.getElementById('push-app-id') as HTMLInputElement).value.trim(),
    messaging_sender_id: (document.getElementById('push-sender-id') as HTMLInputElement).value.trim(),
    service_account_json: (document.getElementById('push-service-account') as HTMLTextAreaElement).value.trim(),
    enabled: (document.getElementById('push-enabled') as HTMLInputElement).checked
  };
  const res = await fetch('/api/push/settings', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  const result = await res.json();
  document.getElementById('push-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">Push settings saved.</div>'
    : '<div class="alert alert-danger">Error: ' + (result.error || '') + '</div>';
});

async function testPush(): Promise<void> {
  const el = document.getElementById('push-result')!;
  el.innerHTML = '<div class="alert alert-info">Sending test...</div>';
  await ensureCSRF();
  const res = await fetch('/api/push/test', { method: 'POST', headers: csrfHeaders() });
  const data = await res.json();
  el.innerHTML = res.ok
    ? '<div class="alert alert-success">Sent to ' + (data.sent || 0) + ' device(s)'
      + (data.failed ? ', ' + data.failed + ' failed' : '')
      + (data.unregistered ? ', ' + data.unregistered + ' stale token(s) removed' : '') + '.</div>'
    : '<div class="alert alert-danger">Error: ' + (data.error || '') + '</div>';
}

function logout(): void {
  fetch('/api/logout', { method: 'POST' }).then(() => window.location.href = '/login.html');
}

async function loadMemoriesConfig(): Promise<void> {
  try {
    const res = await fetch('/api/memories/config');
    const cfg = await res.json();
    (document.getElementById('memories-enabled') as HTMLInputElement).checked = cfg.enabled || false;
    (document.getElementById('memories-days') as HTMLInputElement).value = cfg.days_window || 3;
    document.getElementById('memories-days-label')!.textContent = cfg.days_window || 3;
    (document.getElementById('memories-email') as HTMLInputElement).checked = cfg.email_enabled || false;
  } catch (e) { }
}

document.getElementById('memories-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    enabled: (document.getElementById('memories-enabled') as HTMLInputElement).checked,
    days_window: parseInt((document.getElementById('memories-days') as HTMLInputElement).value) || 3,
    email_enabled: (document.getElementById('memories-email') as HTMLInputElement).checked
  };
  const res = await fetch('/api/memories/config', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  const result = await res.json();
  document.getElementById('memories-config-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">Memories settings saved.</div>'
    : '<div class="alert alert-danger">Error: ' + (result.error || '') + '</div>';
});

async function loadMemories(): Promise<void> {
  const list = document.getElementById('memories-list')!;
  list.innerHTML = '<div class="text-center text-muted py-4"><i class="fa-solid fa-spinner fa-spin me-2"></i>Loading...</div>';
  try {
    const res = await fetch('/api/memories');
    const memories = await res.json();
    if (!memories.length) {
      list.innerHTML = '<div class="text-center text-muted py-4"><i class="fa-solid fa-clock-rotate-left me-2" style="font-size:2rem"></i><p class="mt-2">No memories for today. Add some events from past years to see them here.</p></div>';
      return;
    }
    memories.sort((a: any, b: any) => a.years_ago - b.years_ago);
    list.innerHTML = memories.map((m: any) => {
      const icon = m.media_type === 'video' ? 'fa-video' : m.media_type === 'audio' ? 'fa-music' : 'fa-image';
      return '<div class="d-flex align-items-start gap-3 p-3 border-bottom animate-in">'
        + '<div class="flex-shrink-0" style="width:48px;height:48px;background:var(--primary-glow);border-radius:8px;display:flex;align-items:center;justify-content:center;color:var(--primary);font-weight:700;font-size:1.1rem">' + m.years_ago + '</div>'
        + '<div class="flex-grow-1" style="min-width:0">'
        + '<div class="fw-semibold">' + escapeHtml(m.title) + '</div>'
        + '<div class="text-muted" style="font-size:0.85rem">' + m.years_ago + ' year' + (m.years_ago > 1 ? 's' : '') + ' ago &middot; ' + m.date + '</div>'
        + (m.location ? '<div class="text-muted" style="font-size:0.8rem"><i class="fa-solid fa-location-dot me-1"></i>' + escapeHtml(m.location) + '</div>' : '')
        + '</div>'
        + (m.thumbnail ? '<img src="' + m.thumbnail + '" class="rounded flex-shrink-0" style="width:64px;height:64px;object-fit:cover" alt="">'
          : m.media_url ? '<i class="fa-solid ' + icon + '" style="font-size:1.5rem;color:var(--text-muted)"></i>' : '')
        + '</div>';
    }).join('');
  } catch (e) {
    list.innerHTML = '<div class="alert alert-danger">Failed to load memories</div>';
  }
}

async function sendMemoriesNow(btn?: HTMLButtonElement): Promise<void> {
  if (!btn) return;
  const origText = btn.innerHTML;
  btn.disabled = true;
  btn.innerHTML = '<i class="fa-solid fa-spinner fa-spin me-1"></i> Sending...';
  await ensureCSRF();
  const res = await fetch('/api/memories/send', { method: 'POST', headers: csrfHeaders() });
  const data = await res.json();
  document.getElementById('memories-config-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">' + (data.message || 'Sent!') + '</div>'
    : '<div class="alert alert-danger">Error: ' + (data.error || '') + '</div>';
  btn.disabled = false;
  btn.innerHTML = origText;
}

async function loadImmichConfig(): Promise<void> {
  try {
    const res = await fetch('/api/immich/config');
    const cfg = await res.json();
    (document.getElementById('immich-url') as HTMLInputElement).value = cfg.url || '';
    const immichKey = document.getElementById('immich-api-key') as HTMLInputElement;
    immichKey.value = '';
    if (cfg.api_key) immichKey.placeholder = '•••• configured — leave blank to keep';
  } catch (e) { }
}

let selectedImmichMemories: string[] = [];

document.getElementById('immich-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    url: (document.getElementById('immich-url') as HTMLInputElement).value,
    api_key: (document.getElementById('immich-api-key') as HTMLInputElement).value,
    enabled: true
  };
  const res = await fetch('/api/immich/config', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  const result = await res.json();
  document.getElementById('immich-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">Immich settings saved.</div>'
    : '<div class="alert alert-danger">Error: ' + (result.error || '') + '</div>';
});

async function loadUmamiConfig(): Promise<void> {
  try {
    const res = await fetch('/api/umami/config');
    const cfg = await res.json();
    (document.getElementById('umami-url') as HTMLInputElement).value = cfg.url || '';
    (document.getElementById('umami-site-id') as HTMLInputElement).value = cfg.site_id || '';
    (document.getElementById('umami-enabled') as HTMLInputElement).checked = cfg.enabled || false;
  } catch (e) { }
}

document.getElementById('umami-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    url: (document.getElementById('umami-url') as HTMLInputElement).value,
    site_id: (document.getElementById('umami-site-id') as HTMLInputElement).value,
    enabled: (document.getElementById('umami-enabled') as HTMLInputElement).checked
  };
  const res = await fetch('/api/umami/config', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  const result = await res.json();
  document.getElementById('umami-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">Umami settings saved.</div>'
    : '<div class="alert alert-danger">Error: ' + (result.error || '') + '</div>';
});

async function testImmich(): Promise<void> {
  const el = document.getElementById('immich-result')!;
  el.innerHTML = '<div class="alert alert-info">Testing connection...</div>';
  await ensureCSRF();
  const res = await fetch('/api/immich/test', { method: 'POST', headers: csrfHeaders() });
  const data = await res.json();
  el.innerHTML = res.ok
    ? '<div class="alert alert-success">' + (data.message || 'Connection successful!') + '</div>'
    : '<div class="alert alert-danger">Error: ' + (data.error || '') + '</div>';
}

async function loadImmichMemories(): Promise<void> {
  const list = document.getElementById('immich-memories-list')!;
  list.innerHTML = '<div class="text-center text-muted py-4"><i class="fa-solid fa-spinner fa-spin me-2"></i>Loading Immich memories...</div>';
  selectedImmichMemories = [];
  try {
    const res = await fetch('/api/immich/memories');
    if (!res.ok) {
      const err = await res.json();
      list.innerHTML = '<div class="alert alert-warning">' + (err.error || 'Could not fetch Immich memories. Please check your connection settings.') + '</div>';
      return;
    }
    const memories = await res.json();
    if (!memories || !memories.length) {
      list.innerHTML = '<div class="text-center text-muted py-4"><i class="fa-solid fa-cloud me-2" style="font-size:2rem"></i><p class="mt-2">No memories found from Immich for today.</p></div>';
      return;
    }
    list.innerHTML = '<div class="mb-2"><label class="form-check"><input class="form-check-input" type="checkbox" id="immich-select-all" onchange="toggleSelectAllImmich()"> <span class="form-check-label">Select all</span></label></div>'
      + memories.map((m: any, i: number) => {
        const imgSrc = m.thumbnail_url ? '<img src="' + m.thumbnail_url + '" onerror="this.style.display=\'none\'" class="rounded" style="width:64px;height:64px;object-fit:cover" alt="">' : '<i class="fa-solid fa-image" style="font-size:1.5rem;color:var(--text-muted)"></i>';
        return '<div class="d-flex align-items-start gap-3 p-3 border-bottom animate-in">'
          + '<div class="form-check"><input class="form-check-input immich-checkbox" type="checkbox" value="' + m.id + '" data-index="' + i + '"></div>'
          + '<div class="flex-shrink-0">' + imgSrc + '</div>'
          + '<div class="flex-grow-1" style="min-width:0">'
          + '<div class="fw-semibold">' + escapeHtml(m.originalFileName || m.description || 'Unknown') + '</div>'
          + '<div class="text-muted" style="font-size:0.85rem">' + (m.memory_date || 'Memory') + (m.type ? ' &middot; ' + m.type : '') + '</div>'
          + '</div></div>';
      }).join('');
  } catch (e) {
    list.innerHTML = '<div class="alert alert-danger">Failed to load memories from Immich</div>';
  }
}

function toggleSelectAllImmich(): void {
  const selectAll = document.getElementById('immich-select-all') as HTMLInputElement;
  const checkboxes = document.querySelectorAll('.immich-checkbox') as NodeListOf<HTMLInputElement>;
  checkboxes.forEach(cb => cb.checked = selectAll.checked);
}

async function importSelectedImmichMemories(): Promise<void> {
  const checkboxes = document.querySelectorAll('.immich-checkbox:checked') as NodeListOf<HTMLInputElement>;
  const ids = Array.from(checkboxes).map(cb => cb.value);
  if (!ids.length) {
    document.getElementById('immich-import-result')!.innerHTML = '<div class="alert alert-warning">Please select at least one memory to import.</div>';
    return;
  }
  const resultEl = document.getElementById('immich-import-result')!;
  resultEl.innerHTML = '<div class="alert alert-info"><i class="fa-solid fa-spinner fa-spin me-1"></i> Importing ' + ids.length + ' memories...</div>';
  await ensureCSRF();
  const res = await fetch('/api/immich/import', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(ids)
  });
  const data = await res.json();
  if (res.ok) {
    resultEl.innerHTML = '<div class="alert alert-success"><i class="fa-solid fa-check me-1"></i> Successfully imported ' + data.imported + ' memories from Immich.</div>';
    loadImmichMemories();
  } else {
    resultEl.innerHTML = '<div class="alert alert-danger">Error: ' + (data.error || '') + '</div>';
  }
}

async function loadBGGConfig(): Promise<void> {
  try {
    const res = await fetch('/api/bgg/config');
    const cfg = await res.json();
    (document.getElementById('bgg-username') as HTMLInputElement).value = cfg.username || '';
    (document.getElementById('bgg-enabled') as HTMLInputElement).checked = cfg.enabled || false;
  } catch (e) { }
}

document.getElementById('bgg-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  await ensureCSRF();
  const data = {
    username: (document.getElementById('bgg-username') as HTMLInputElement).value,
    enabled: (document.getElementById('bgg-enabled') as HTMLInputElement).checked
  };
  const res = await fetch('/api/bgg/config', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  const result = await res.json();
  document.getElementById('bgg-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">BGG settings saved.</div>'
    : '<div class="alert alert-danger">Error: ' + (result.error || '') + '</div>';
});

async function testBGG(): Promise<void> {
  const el = document.getElementById('bgg-result')!;
  el.innerHTML = '<div class="alert alert-info">Testing connection...</div>';
  await ensureCSRF();
  const res = await fetch('/api/bgg/test', { method: 'POST', headers: csrfHeaders() });
  const data = await res.json();
  el.innerHTML = res.ok
    ? '<div class="alert alert-success">' + (data.message || 'Connection successful!') + '</div>'
    : '<div class="alert alert-danger">Error: ' + (data.error || '') + '</div>';
}

async function syncBGG(): Promise<void> {
  const el = document.getElementById('bgg-sync-result')!;
  el.innerHTML = '<div class="alert alert-info"><i class="fa-solid fa-spinner fa-spin me-1"></i> Syncing BGG plays...</div>';
  await ensureCSRF();
  const res = await fetch('/api/bgg/sync', { method: 'POST', headers: csrfHeaders() });
  const data = await res.json();
  if (res.ok) {
    el.innerHTML = '<div class="alert alert-success"><i class="fa-solid fa-check me-1"></i> ' + (data.message || ('Imported ' + data.imported + ' plays')) + '</div>';
  } else {
    el.innerHTML = '<div class="alert alert-danger">Error: ' + (data.error || '') + '</div>';
  }
}

async function loadEmailConfig(): Promise<void> {
  try {
    const res = await fetch('/api/email/config');
    const cfg = await res.json();
    (document.getElementById('email-host') as HTMLInputElement).value = cfg.smtp_host || '';
    (document.getElementById('email-port') as HTMLInputElement).value = cfg.smtp_port || 587;
    (document.getElementById('email-user') as HTMLInputElement).value = cfg.smtp_user || '';
    const emailPass = document.getElementById('email-pass') as HTMLInputElement;
    emailPass.value = '';
    if (cfg.smtp_pass) emailPass.placeholder = '•••• configured — leave blank to keep';
    (document.getElementById('email-from') as HTMLInputElement).value = cfg.from_addr || '';
    (document.getElementById('email-to') as HTMLInputElement).value = cfg.to_addr || '';
  } catch (e) { }
}

document.getElementById('email-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    smtp_host: (document.getElementById('email-host') as HTMLInputElement).value,
    smtp_port: parseInt((document.getElementById('email-port') as HTMLInputElement).value) || 587,
    smtp_user: (document.getElementById('email-user') as HTMLInputElement).value,
    smtp_pass: (document.getElementById('email-pass') as HTMLInputElement).value,
    from_addr: (document.getElementById('email-from') as HTMLInputElement).value,
    to_addr: (document.getElementById('email-to') as HTMLInputElement).value
  };
  const res = await fetch('/api/email/config', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  const result = await res.json();
  document.getElementById('email-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">Email settings saved.</div>'
    : '<div class="alert alert-danger">Error: ' + (result.error || '') + '</div>';
});

async function testEmailConfig(): Promise<void> {
  const el = document.getElementById('email-result')!;
  el.innerHTML = '<div class="alert alert-info">Sending test email...</div>';
  await ensureCSRF();
  const res = await fetch('/api/email/test', { method: 'POST', headers: csrfHeaders() });
  const data = await res.json();
  el.innerHTML = res.ok
    ? '<div class="alert alert-success">Test email sent successfully!</div>'
    : '<div class="alert alert-danger">Error: ' + (data.error || '') + '</div>';
}

let adminUsers: any[] = [];

async function loadUsers(): Promise<void> {
  try {
    const res = await fetch('/api/users');
    adminUsers = await res.json();
    renderUserList();
    updateUserSelect();
    renderEventList();
  } catch (e) { console.error('Failed to load users', e); }
}

function renderUserList(): void {
  const container = document.getElementById('user-list');
  if (!container) return;
  if (!adminUsers.length) {
    container.innerHTML = '<div class="col-12"><div class="empty-state"><i class="fa-solid fa-users"></i><p>No users yet</p></div></div>';
    return;
  }
  container.innerHTML = adminUsers.map((u: any) => `
    <div class="col-md-6 col-lg-4">
      <div class="person-card">
        <div class="person-avatar-placeholder" style="background:${u.color || '#B5452B'}">
          <i class="fa-solid fa-user" style="color:white;font-size:1.2rem"></i>
        </div>
        <div class="person-info">
          <div class="name">${escapeHtml(u.display_name || u.username)}</div>
          <div class="meta">@${escapeHtml(u.username)} ${u.event_count ? '· ' + u.event_count + ' events' : ''}</div>
        </div>
        <div class="person-stats">
          <button class="btn btn-sm btn-outline-primary" onclick="openUserModal(${u.id})"><i class="fa-solid fa-pen"></i></button>
          <button class="btn btn-sm btn-outline-danger ms-1" onclick="deleteAdminUser(${u.id})"><i class="fa-solid fa-trash"></i></button>
        </div>
      </div>
    </div>
  `).join('');
}

function updateUserSelect(): void {
  const select = document.getElementById('event-user') as HTMLSelectElement;
  if (!select) return;
  const val = select.value;
  select.innerHTML = '<option value="0">Default</option>' + adminUsers.map((u: any) => `<option value="${u.id}">${escapeHtml(u.display_name || u.username)}</option>`).join('');
  select.value = val;
}

function openUserModal(userId?: number): void {
  (document.getElementById('user-form') as HTMLFormElement).reset();
  (document.getElementById('user-id') as HTMLInputElement).value = '0';
  (document.getElementById('user-color') as HTMLInputElement).value = '#B5452B';
  (document.getElementById('user-email') as HTMLInputElement).value = '';
  document.getElementById('userModalLabel')!.textContent = 'Add User';
  if (userId) {
    const u = adminUsers.find((u: any) => u.id === userId);
    if (u) {
      document.getElementById('userModalLabel')!.textContent = 'Edit User';
      (document.getElementById('user-id') as HTMLInputElement).value = u.id;
      (document.getElementById('user-username') as HTMLInputElement).value = u.username;
      (document.getElementById('user-display-name') as HTMLInputElement).value = u.display_name || '';
      (document.getElementById('user-email') as HTMLInputElement).value = u.email || '';
      (document.getElementById('user-color') as HTMLInputElement).value = u.color || '#B5452B';
    }
  }
  new bootstrap.Modal(document.getElementById('userModal')).show();
}

document.getElementById('user-form')?.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    id: parseInt((document.getElementById('user-id') as HTMLInputElement).value) || 0,
    username: (document.getElementById('user-username') as HTMLInputElement).value,
    display_name: (document.getElementById('user-display-name') as HTMLInputElement).value,
    email: (document.getElementById('user-email') as HTMLInputElement).value,
    color: (document.getElementById('user-color') as HTMLInputElement).value
  };
  const res = await fetch('/api/users', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  if (res.ok) {
    bootstrap.Modal.getInstance(document.getElementById('userModal'))!.hide();
    await loadUsers();
  } else alert('Failed to save user');
});

async function deleteAdminUser(id: number): Promise<void> {
  if (!confirm('Delete this user? Their events will be unlinked.')) return;
  await ensureCSRF();
  const res = await fetch('/api/users?id=' + id, { method: 'DELETE', headers: csrfHeaders() });
  if (res.ok) await loadUsers();
  else alert('Failed to delete user');
}

async function loadOllamaConfig(): Promise<void> {
  try {
    const res = await fetch('/api/ollama/config');
    const cfg = await res.json();
    (document.getElementById('ollama-url') as HTMLInputElement).value = cfg.url || 'http://localhost:11434';
    (document.getElementById('ollama-model') as HTMLInputElement).value = cfg.model || 'llama3.2';
    (document.getElementById('ollama-enabled') as HTMLInputElement).checked = cfg.enabled || false;
  } catch (e) { }
}

document.getElementById('ollama-form')!.addEventListener('submit', async (e) => {
  e.preventDefault();
  const data = {
    url: (document.getElementById('ollama-url') as HTMLInputElement).value,
    model: (document.getElementById('ollama-model') as HTMLInputElement).value,
    enabled: (document.getElementById('ollama-enabled') as HTMLInputElement).checked
  };
  const res = await fetch('/api/ollama/config', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  document.getElementById('ollama-result')!.innerHTML = res.ok
    ? '<div class="alert alert-success">AI settings saved.</div>'
    : '<div class="alert alert-danger">Failed to save.</div>';
});

document.getElementById('backup-config-form')!.addEventListener('submit', saveBackupConfig);

async function fetchEventWeather(): Promise<void> {
  const lat = (document.getElementById('event-latitude') as HTMLInputElement).value;
  const lng = (document.getElementById('event-longitude') as HTMLInputElement).value;
  const date = (document.getElementById('event-date') as HTMLInputElement).value;
  const id = parseInt((document.getElementById('event-id') as HTMLInputElement).value) || 0;
  if (!lat || !lng || !date) { alert('Set date, latitude, and longitude first'); return; }
  const el = document.getElementById('weather-display')!;
  el.textContent = 'Fetching...';
  try {
    const res = await fetch('/api/weather/fetch', {
      method: 'POST',
      headers: csrfHeaders('application/json'),
      body: JSON.stringify({ event_id: id, latitude: parseFloat(lat), longitude: parseFloat(lng), date: date })
    });
    const data = await res.json();
    if (res.ok) {
      el.innerHTML = '<i class="fa-solid fa-' + data.icon + '"></i> ' + Math.round(data.temperature) + '°C ' + data.condition;
      (el as any).dataset.weather = JSON.stringify(data);
    } else {
      el.textContent = 'Weather: ' + (data.error || 'unavailable');
    }
  } catch (e) { el.textContent = 'Weather fetch failed'; }
}

async function autoTagEvent(btn?: HTMLButtonElement): Promise<void> {
  const title = (document.getElementById('event-title') as HTMLInputElement).value;
  const desc = (document.getElementById('event-desc') as HTMLTextAreaElement).value;
  const loc = (document.getElementById('event-location') as HTMLInputElement).value;
  if (!title) { alert('Enter a title first'); return; }
  if (!btn) return;
  const orig = btn.innerHTML;
  btn.disabled = true;
  btn.innerHTML = '<i class="fa-solid fa-spinner fa-spin"></i> Analyzing...';
  try {
    const res = await fetch('/api/auto-tag', {
      method: 'POST',
      headers: csrfHeaders('application/json'),
      body: JSON.stringify({ title, description: desc, location: loc })
    });
    const data = await res.json();
    if (res.ok && data.tags) {
      data.tags.forEach((t: string) => addTag(t));
    } else {
      alert('Auto-tag failed: ' + (data.error || 'unknown'));
    }
  } catch (e) { alert('Auto-tag failed'); }
  btn.disabled = false;
  btn.innerHTML = orig;
}

async function loadBackups(): Promise<void> {
  const tbody = document.getElementById('backup-list')!;
  try {
    const res = await fetch('/api/backups', { headers: csrfHeaders() });
    const backups = await res.json();
    tbody.innerHTML = backups.map((b: any) => '<tr><td>' + escapeHtml(b.name) + '</td><td>' + formatSize(b.size) + '</td><td>' + new Date(b.date).toLocaleString() + '</td></tr>').join('');
  } catch (e) { tbody.innerHTML = '<tr><td colspan="3" class="text-muted">Failed to load backups</td></tr>'; }
}

async function createBackup(btn?: HTMLButtonElement): Promise<void> {
  if (!btn) return;
  const orig = btn.innerHTML;
  btn.disabled = true;
  btn.innerHTML = '<i class="fa-solid fa-spinner fa-spin"></i> Backing up...';
  try {
    const res = await fetch('/api/backup', { method: 'POST', headers: csrfHeaders('application/json') });
    const data = await res.json();
    if (res.ok) {
      document.getElementById('backup-result')!.innerHTML = '<div class="alert alert-success mb-0">Backup created successfully</div>';
      loadBackups();
    } else {
      document.getElementById('backup-result')!.innerHTML = '<div class="alert alert-danger mb-0">Backup failed: ' + (data.error || 'unknown') + '</div>';
    }
  } catch (e) { document.getElementById('backup-result')!.innerHTML = '<div class="alert alert-danger mb-0">Backup failed</div>'; }
  btn.disabled = false;
  btn.innerHTML = orig;
}

async function loadBackupConfig(): Promise<void> {
  try {
    const res = await fetch('/api/backup/config', { headers: csrfHeaders() });
    const cfg = await res.json();
    (document.getElementById('backup-retention-days') as HTMLInputElement).value = cfg.retention_days;
    (document.getElementById('backup-auto-prune') as HTMLInputElement).checked = cfg.auto_prune;
  } catch (e) { console.error('Failed to load backup config', e); }
}

async function saveBackupConfig(e: Event): Promise<void> {
  e.preventDefault();
  const btn = e.target instanceof HTMLButtonElement ? e.target : (e.target as HTMLElement).querySelector('button[type="submit"]') as HTMLButtonElement;
  const orig = btn.innerHTML;
  btn.disabled = true;
  btn.innerHTML = '<i class="fa-solid fa-spinner fa-spin"></i> Saving...';
  try {
    const res = await fetch('/api/backup/config', {
      method: 'POST',
      headers: csrfHeaders('application/json'),
      body: JSON.stringify({
        retention_days: parseInt((document.getElementById('backup-retention-days') as HTMLInputElement).value) || 7,
        auto_prune: (document.getElementById('backup-auto-prune') as HTMLInputElement).checked
      })
    });
    if (res.ok) {
      document.getElementById('backup-config-result')!.innerHTML = '<div class="alert alert-success mb-0">Backup config saved</div>';
    } else {
      document.getElementById('backup-config-result')!.innerHTML = '<div class="alert alert-danger mb-0">Failed to save backup config</div>';
    }
  } catch (e) { document.getElementById('backup-config-result')!.innerHTML = '<div class="alert alert-danger mb-0">Failed to save backup config</div>'; }
  btn.disabled = false;
  btn.innerHTML = orig;
}

let allTags: { name: string; count: number }[] = [];

async function loadTags(): Promise<void> {
  try {
    const res = await fetch('/api/tags');
    allTags = await res.json();
    renderTagCloud();
    renderTagTable();
    populateMergeSelects();
  } catch (e) { console.error('Failed to load tags', e); }
}

function renderTagCloud(): void {
  const container = document.getElementById('tag-cloud');
  if (!container) return;
  if (!allTags.length) {
    container.innerHTML = '<div class="text-muted">No tags found</div>';
    return;
  }
  const maxCount = Math.max(...allTags.map(t => t.count), 1);
  container.innerHTML = allTags.map(t => {
    const size = 0.75 + (t.count / maxCount) * 1.0;
    return '<span class="badge bg-primary me-1 mb-1" style="font-size:' + size.toFixed(1) + 'rem;cursor:pointer" onclick="filterEventsByTag(\'' + escapeHtml(t.name) + '\')" title="' + t.count + ' events">' + escapeHtml(t.name) + ' (' + t.count + ')</span>';
  }).join('');
}

function renderTagTable(): void {
  const container = document.getElementById('tag-manager-table');
  if (!container) return;
  if (!allTags.length) {
    container.innerHTML = '<div class="text-muted text-center py-3">No tags found. Tags appear as you add them to events.</div>';
    return;
  }
  container.innerHTML = `
    <div class="table-responsive">
      <table class="table table-sm table-hover">
        <thead>
          <tr>
            <th>Tag</th>
            <th>Count</th>
            <th>Actions</th>
          </tr>
        </thead>
        <tbody>
          ${allTags.map(t => `
            <tr>
              <td><span class="badge bg-primary">${escapeHtml(t.name)}</span></td>
              <td>${t.count}</td>
              <td>
                <button class="btn btn-sm btn-outline-info me-1" onclick="renameTagPrompt('${escapeHtml(t.name)}')" title="Rename"><i class="fa-solid fa-pencil"></i></button>
                <button class="btn btn-sm btn-outline-danger" onclick="deleteTagPrompt('${escapeHtml(t.name)}')" title="Delete"><i class="fa-solid fa-trash-can"></i></button>
              </td>
            </tr>
          `).join('')}
        </tbody>
      </table>
    </div>
  `;
}

function populateMergeSelects(): void {
  const source = document.getElementById('merge-source') as HTMLSelectElement;
  const target = document.getElementById('merge-target') as HTMLSelectElement;
  if (!source || !target) return;
  const opts = allTags.map(t => '<option value="' + escapeHtml(t.name) + '">' + escapeHtml(t.name) + ' (' + t.count + ')</option>').join('');
  source.innerHTML = '<option value="">Select source...</option>' + opts;
  target.innerHTML = '<option value="">Select target...</option>' + opts;
}

async function renameTagPrompt(oldName: string): Promise<void> {
  const newName = prompt('Rename "' + oldName + '" to:', oldName);
  if (!newName || newName === oldName) return;
  await ensureCSRF();
  const res = await fetch('/api/tags/rename', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ old_name: oldName, new_name: newName })
  });
  if (res.ok) {
    await loadTags();
    showResult('tag-manager-table', 'Tag renamed successfully');
  } else {
    const err = await res.json();
    alert('Rename failed: ' + (err.error || ''));
  }
}

async function deleteTagPrompt(name: string): Promise<void> {
  if (!confirm('Delete tag "' + name + '"? This will remove it from all events.')) return;
  await ensureCSRF();
  const res = await fetch('/api/tags/delete', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ name })
  });
  if (res.ok) {
    await loadTags();
    showResult('tag-manager-table', 'Tag deleted successfully');
  } else {
    const err = await res.json();
    alert('Delete failed: ' + (err.error || ''));
  }
}

async function mergeTags(): Promise<void> {
  const source = (document.getElementById('merge-source') as HTMLSelectElement).value;
  const target = (document.getElementById('merge-target') as HTMLSelectElement).value;
  if (!source || !target) { alert('Select both source and target tags'); return; }
  if (source === target) { alert('Source and target must be different'); return; }
  if (!confirm('Merge "' + source + '" into "' + target + '"? This cannot be undone.')) return;
  await ensureCSRF();
  const res = await fetch('/api/tags/merge', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ source, target })
  });
  if (res.ok) {
    await loadTags();
    (document.getElementById('merge-result') as HTMLElement).innerHTML = '<div class="alert alert-success mt-2 mb-0 py-2">Merged "' + source + '" into "' + target + '"</div>';
    setTimeout(() => { (document.getElementById('merge-result') as HTMLElement).innerHTML = ''; }, 3000);
  } else {
    const err = await res.json();
    alert('Merge failed: ' + (err.error || ''));
  }
}

function showResult(id: string, msg: string): void {
  const el = document.getElementById(id);
  if (!el) return;
  const div = document.createElement('div');
  div.className = 'alert alert-success mt-2 mb-0 py-2';
  div.textContent = msg;
  el.prepend(div);
  setTimeout(() => div.remove(), 3000);
}

function filterEventsByTag(tag: string): void {
  (document.getElementById('events-tab') as HTMLElement).click();
  const searchInput = document.getElementById('event-search') as HTMLInputElement;
  searchInput.value = tag;
  debouncedSearch();
}

function formatSize(bytes: number): string { return formatBytes(bytes); }

// BATCH OPERATIONS
function toggleSelectAllEvents(): void {
  const checked = (document.getElementById('select-all-events') as HTMLInputElement).checked;
  document.querySelectorAll('.event-select-cb').forEach(cb => (cb as HTMLInputElement).checked = checked);
  updateBatchButton();
}

function updateBatchButton(): void {
  const selected = document.querySelectorAll('.event-select-cb:checked').length;
  const btn = document.getElementById('batch-actions') as HTMLElement;
  if (!btn) return;
  btn.style.display = selected > 0 ? 'flex' : 'none';
  document.getElementById('batch-count')!.textContent = String(selected);
}

function getSelectedEventIds(): number[] {
  const ids: number[] = [];
  document.querySelectorAll('.event-select-cb:checked').forEach(cb => ids.push(parseInt((cb as HTMLInputElement).value)));
  return ids;
}

async function batchDelete(): Promise<void> {
  const ids = getSelectedEventIds();
  if (!ids.length || !confirm('Delete ' + ids.length + ' events?')) return;
  await ensureCSRF();
  const res = await fetch('/api/events/batch', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ ids, action: 'delete' })
  });
  if (res.ok) {
    (document.getElementById('select-all-events') as HTMLInputElement).checked = false;
    await loadEvents();
  } else alert('Batch delete failed');
}

async function batchAddTags(): Promise<void> {
  const ids = getSelectedEventIds();
  if (!ids.length) return;
  const tags = prompt('Enter tags to add (comma separated):');
  if (!tags) return;
  await ensureCSRF();
  const res = await fetch('/api/events/batch', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ ids, action: 'add_tags', tags })
  });
  if (res.ok) {
    (document.getElementById('select-all-events') as HTMLInputElement).checked = false;
    await loadEvents();
  } else alert('Batch add tags failed');
}

async function batchSetPerson(): Promise<void> {
  const ids = getSelectedEventIds();
  if (!ids.length) return;
  const personId = (document.getElementById('filter-person') as HTMLSelectElement).value;
  if (!personId) { alert('Select a person from the filter dropdown first'); return; }
  await ensureCSRF();
  const res = await fetch('/api/events/batch', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ ids, action: 'set_person', person_id: parseInt(personId) })
  });
  if (res.ok) {
    (document.getElementById('select-all-events') as HTMLInputElement).checked = false;
    await loadEvents();
  } else alert('Batch set person failed');
}

// FAVORITES
async function toggleFav(id: number): Promise<void> {
  await ensureCSRF();
  await fetch('/api/events/favorite', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ id })
  });
  await loadEvents();
}

// TEMPLATES
let templates: any[] = [];

async function loadTemplates(): Promise<void> {
  try {
    const res = await fetch('/api/templates');
    templates = await res.json();
    renderTemplateList();
  } catch (e) { console.error('Failed to load templates', e); }
}

function renderTemplateList(): void {
  const list = document.getElementById('template-list');
  if (!list) return;
  list.innerHTML = templates.map((t: any) => {
    const pname = t.person_id ? getPersonName(t.person_id) : '';
    return `<tr>
      <td><span class="fw-medium">${escapeHtml(t.title)}</span></td>
      <td>${t.tags ? '<span class="text-muted">' + escapeHtml(t.tags) + '</span>' : '<span class="text-muted">—</span>'}</td>
      <td>${t.location ? escapeHtml(t.location) : '<span class="text-muted">—</span>'}</td>
      <td>${pname || '<span class="text-muted">—</span>'}</td>
      <td class="text-end pe-3">
        <button class="btn btn-sm btn-outline-primary me-1" onclick="editTemplate(${t.id})" title="Edit"><i class="fa-solid fa-pen"></i></button>
        <button class="btn btn-sm btn-outline-danger" onclick="deleteTemplate(${t.id})" title="Delete"><i class="fa-solid fa-trash"></i></button>
      </td>
    </tr>`;
  }).join('');
}

function populateTemplatePersonSelect(): void {
  const sel = document.getElementById('template-person') as HTMLSelectElement;
  if (!sel) return;
  sel.innerHTML = '<option value="0">None</option>' + allPersons.map((p: any) => `<option value="${p.id}">${escapeHtml(p.name)}</option>`).join('');
}

function populateTemplateUserSelect(): void {
  const sel = document.getElementById('template-user') as HTMLSelectElement;
  if (!sel) return;
  fetch('/api/users').then(r => r.json()).then(users => {
    sel.innerHTML = users.map((u: any) => `<option value="${u.id}">${escapeHtml(u.display_name || u.username)}</option>`).join('');
  }).catch(() => {});
}

function openTemplateModal(template?: any): void {
  (document.getElementById('template-form') as HTMLFormElement).reset();
  (document.getElementById('template-id') as HTMLInputElement).value = '0';
  document.getElementById('templateModalLabel')!.textContent = 'Add Template';
  document.getElementById('template-result')!.innerHTML = '';
  if (template) {
    document.getElementById('templateModalLabel')!.textContent = 'Edit Template';
    (document.getElementById('template-id') as HTMLInputElement).value = template.id;
    (document.getElementById('template-title') as HTMLInputElement).value = template.title;
    (document.getElementById('template-desc') as HTMLTextAreaElement).value = template.description || '';
    (document.getElementById('template-tags') as HTMLInputElement).value = template.tags || '';
    (document.getElementById('template-location') as HTMLInputElement).value = template.location || '';
    (document.getElementById('template-person') as HTMLSelectElement).value = template.person_id || 0;
    (document.getElementById('template-user') as HTMLSelectElement).value = template.user_id || 0;
    (document.getElementById('template-media-type') as HTMLSelectElement).value = template.media_type || 'image';
  }
  new bootstrap.Modal(document.getElementById('templateModal')).show();
}

function editTemplate(id: number): void {
  const t = templates.find((t: any) => t.id === id);
  if (t) openTemplateModal(t);
}

async function deleteTemplate(id: number): Promise<void> {
  if (!confirm('Delete this template?')) return;
  await ensureCSRF();
  await fetch('/api/templates?id=' + id, { method: 'DELETE', headers: csrfHeaders() });
  await loadTemplates();
}

document.getElementById('template-form')?.addEventListener('submit', async (e) => {
  e.preventDefault();
  await ensureCSRF();
  const data = {
    id: parseInt((document.getElementById('template-id') as HTMLInputElement).value) || 0,
    title: (document.getElementById('template-title') as HTMLInputElement).value,
    description: (document.getElementById('template-desc') as HTMLTextAreaElement).value,
    tags: (document.getElementById('template-tags') as HTMLInputElement).value,
    location: (document.getElementById('template-location') as HTMLInputElement).value,
    person_id: parseInt((document.getElementById('template-person') as HTMLSelectElement).value) || 0,
    user_id: parseInt((document.getElementById('template-user') as HTMLSelectElement).value) || 0,
    media_type: (document.getElementById('template-media-type') as HTMLSelectElement).value
  };
  const res = await fetch('/api/templates', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  document.getElementById('template-result')!.innerHTML = res.ok
    ? '<span class="text-success">Saved!</span>'
    : '<span class="text-danger">Failed to save</span>';
  if (res.ok) {
    bootstrap.Modal.getInstance(document.getElementById('templateModal'))!.hide();
    await loadTemplates();
  }
});

// COLLECTIONS
let collections: any[] = [];

async function loadCollections(): Promise<void> {
  try {
    const res = await fetch('/api/collections');
    collections = await res.json();
    renderCollectionList();
    updateCollectionFilter();
  } catch (e) { console.error('Failed to load collections', e); }
}

function renderCollectionList(): void {
  const container = document.getElementById('collection-list');
  if (!container) return;
  if (!collections.length) {
    container.innerHTML = '<div class="col-12"><div class="empty-state"><i class="fa-solid fa-folder-open"></i><p>No collections yet</p></div></div>';
    return;
  }
  container.innerHTML = collections.map((c: any) => {
    const initial = c.name ? c.name[0].toUpperCase() : '?';
    return `<div class="col-md-6 col-lg-4">
      <div class="card h-100" style="border-left:4px solid ${c.color || '#B5452B'}">
        <div class="card-body">
          <div class="d-flex justify-content-between align-items-start mb-2">
            <div>
              <h6 class="fw-bold mb-1">${escapeHtml(c.name)}</h6>
              ${c.description ? '<p class="text-muted small mb-0">' + escapeHtml(c.description.substring(0, 80)) + '</p>' : ''}
            </div>
            <div class="d-flex gap-1">
              <button class="btn btn-sm btn-outline-primary" onclick="editCollection(${c.id})" title="Edit"><i class="fa-solid fa-pen"></i></button>
              <button class="btn btn-sm btn-outline-danger" onclick="deleteCollection(${c.id})" title="Delete"><i class="fa-solid fa-trash"></i></button>
            </div>
          </div>
          <div class="d-flex justify-content-between align-items-center mt-2">
            <span class="badge bg-primary">${c.event_count || 0} events</span>
          </div>
        </div>
      </div>
    </div>`;
  }).join('');
}

function updateCollectionFilter(): void {
  const sel = document.getElementById('filter-collection') as HTMLSelectElement;
  if (!sel) return;
  sel.innerHTML = '<option value="">All Collections</option>' + collections.map((c: any) => `<option value="${c.id}">${escapeHtml(c.name)}</option>`).join('');
}

function updateCollectionEventSelect(): void {
  const sel = document.getElementById('collection-event-select') as HTMLSelectElement;
  if (!sel) return;
  const data = filteredEvents.length ? filteredEvents : (window as any).events || [];
  sel.innerHTML = '<option value="">Select event...</option>' + data.map((e: any) => `<option value="${e.id}">${escapeHtml(e.title)} (${e.date})</option>`).join('');
}

function openCollectionModal(collection?: any): void {
  (document.getElementById('collection-form') as HTMLFormElement).reset();
  (document.getElementById('collection-id') as HTMLInputElement).value = '0';
  (document.getElementById('collection-color') as HTMLInputElement).value = '#B5452B';
  document.getElementById('collectionModalLabel')!.textContent = 'Add Collection';
  document.getElementById('collection-result')!.innerHTML = '';
  if (collection) {
    document.getElementById('collectionModalLabel')!.textContent = 'Edit Collection';
    (document.getElementById('collection-id') as HTMLInputElement).value = collection.id;
    (document.getElementById('collection-name') as HTMLInputElement).value = collection.name;
    (document.getElementById('collection-desc') as HTMLTextAreaElement).value = collection.description || '';
    (document.getElementById('collection-color') as HTMLInputElement).value = collection.color || '#B5452B';
  }
  new bootstrap.Modal(document.getElementById('collectionModal')).show();
}

function editCollection(id: number): void {
  const c = collections.find((c: any) => c.id === id);
  if (c) openCollectionModal(c);
}

async function deleteCollection(id: number): Promise<void> {
  if (!confirm('Delete this collection? Events will not be deleted.')) return;
  await ensureCSRF();
  await fetch('/api/collections?id=' + id, { method: 'DELETE', headers: csrfHeaders() });
  await loadCollections();
}

document.getElementById('collection-form')?.addEventListener('submit', async (e) => {
  e.preventDefault();
  await ensureCSRF();
  const data = {
    id: parseInt((document.getElementById('collection-id') as HTMLInputElement).value) || 0,
    name: (document.getElementById('collection-name') as HTMLInputElement).value,
    description: (document.getElementById('collection-desc') as HTMLTextAreaElement).value,
    color: (document.getElementById('collection-color') as HTMLInputElement).value
  };
  const res = await fetch('/api/collections', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify(data)
  });
  document.getElementById('collection-result')!.innerHTML = res.ok
    ? '<span class="text-success">Saved!</span>'
    : '<span class="text-danger">Failed to save</span>';
  if (res.ok) {
    bootstrap.Modal.getInstance(document.getElementById('collectionModal'))!.hide();
    await loadCollections();
  }
});

async function addEventToCollection(): Promise<void> {
  const colId = parseInt((document.getElementById('collection-select') as HTMLSelectElement).value);
  const eventId = parseInt((document.getElementById('collection-event-select') as HTMLSelectElement).value);
  const result = document.getElementById('add-to-collection-result')!;
  if (!colId || !eventId) { result.innerHTML = '<span class="text-danger">Select collection and event</span>'; return; }
  await ensureCSRF();
  const res = await fetch('/api/collections/' + colId + '/events', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ event_id: eventId })
  });
  result.innerHTML = res.ok
    ? '<span class="text-success">Added to collection!</span>'
    : '<span class="text-danger">Failed</span>';
}

// ---- LOG VIEWER ----
let logCurrentPage = 0;
const logPageSize = 50;
let logRefreshInterval: any = null;

function severityBadgeHtml(severity: string): string {
  const cls = 'severity-badge severity-' + severity;
  return '<span class="' + cls + '">' + escapeHtml(severity) + '</span>';
}

function formatLogTimestamp(ts: string): string {
  try {
    const d = new Date(ts);
    return d.toLocaleString();
  } catch (e) {
    return ts;
  }
}

async function loadLogs(): Promise<void> {
  const sev = (document.getElementById('log-filter-severity') as HTMLSelectElement).value;
  const src = (document.getElementById('log-filter-source') as HTMLSelectElement).value;
  const q = (document.getElementById('log-filter-search') as HTMLInputElement).value;
  const offset = logCurrentPage * logPageSize;

  let url = '/api/logs?limit=' + logPageSize + '&offset=' + offset;
  if (sev) url += '&severity=' + encodeURIComponent(sev);
  if (src) url += '&source=' + encodeURIComponent(src);
  if (q) url += '&q=' + encodeURIComponent(q);

  try {
    const res = await fetch(url);
    const logs = await res.json();
    const tbody = document.getElementById('log-list');
    if (!tbody) return;

    if (!logs.length) {
      tbody.innerHTML = '<tr><td colspan="5" class="text-center text-muted py-4"><i class="fa-solid fa-inbox me-2" aria-hidden="true"></i>No log entries found</td></tr>';
    } else {
      tbody.innerHTML = logs.map((entry: any) => {
        const metaStr = entry.metadata && Object.keys(entry.metadata).length
          ? '<pre>' + escapeHtml(JSON.stringify(entry.metadata, null, 2)) + '</pre>'
          : '';
        const detailsId = 'log-detail-' + entry.id;
        return '<tr>'
          + '<td class="small text-muted font-monospace" style="font-size:0.75rem">' + formatLogTimestamp(entry.timestamp) + '</td>'
          + '<td>' + severityBadgeHtml(entry.severity) + '</td>'
          + '<td class="small">' + escapeHtml(entry.source) + '</td>'
          + '<td class="small">' + escapeHtml(entry.message) + '</td>'
          + '<td>' + (metaStr
            ? '<span class="log-detail-toggle" onclick="toggleLogDetail(\'' + detailsId + '\')"><i class="fa-solid fa-caret-right me-1" aria-hidden="true"></i>Details</span>'
            : '<span class="text-muted small">—</span>') + '</td>'
          + '</tr>'
          + (metaStr ? '<tr id="' + detailsId + '" class="log-metadata"><td colspan="5" class="p-0"><div class="p-2">' + metaStr + '</div></td></tr>' : '');
      }).join('');
    }

    // Update pagination
    updateLogPagination();
    updateLogSourceFilter();
  } catch (e) {
    const tbody = document.getElementById('log-list');
    if (tbody) tbody.innerHTML = '<tr><td colspan="5" class="text-center text-danger py-4">Failed to load logs</td></tr>';
  }
}

function toggleLogDetail(id: string): void {
  const row = document.getElementById(id);
  if (!row) return;
  row.classList.toggle('show');
}

async function loadLogSettings(): Promise<void> {
  try {
    const res = await fetch('/api/logs/settings');
    const settings = await res.json();
    const sel = document.getElementById('log-min-severity') as HTMLSelectElement;
    if (sel && settings.min_severity) sel.value = settings.min_severity;
  } catch (e) { /* ignore */ }
}

async function saveLogSeverity(severity: string): Promise<void> {
  await ensureCSRF();
  try {
    await fetch('/api/logs/settings', {
      method: 'POST',
      headers: csrfHeaders('application/json'),
      body: JSON.stringify({ min_severity: severity })
    });
  } catch (e) { /* ignore */ }
}

async function clearAllLogs(): Promise<void> {
  if (!confirm('Clear all log entries? This cannot be undone.')) return;
  await ensureCSRF();
  try {
    await fetch('/api/logs', { method: 'DELETE', headers: csrfHeaders() });
    logCurrentPage = 0;
    await loadLogs();
  } catch (e) { /* ignore */ }
}

async function updateLogSourceFilter(): Promise<void> {
  const sel = document.getElementById('log-filter-source') as HTMLSelectElement;
  if (!sel) return;
  const currentVal = sel.value;
  try {
    const res = await fetch('/api/logs/sources');
    const sources = await res.json();
    sel.innerHTML = '<option value="">All Sources</option>'
      + sources.map((s: string) => '<option value="' + escapeHtml(s) + '">' + escapeHtml(s) + '</option>').join('');
    sel.value = currentVal;
  } catch (e) { /* ignore */ }
}

function updateLogPagination(): void {
  const pagination = document.getElementById('log-pagination');
  if (!pagination) return;
  pagination.style.display = '';
  const prevBtn = document.getElementById('log-prev-btn') as HTMLButtonElement;
  const nextBtn = document.getElementById('log-next-btn') as HTMLButtonElement;
  if (prevBtn) prevBtn.disabled = logCurrentPage === 0;
  if (nextBtn) nextBtn.disabled = false; // We'll disable when count < pageSize on next load
  const pageInfo = document.getElementById('log-page-info');
  if (pageInfo) pageInfo.textContent = 'Page ' + (logCurrentPage + 1);
}

function loadLogsPrev(): void {
  if (logCurrentPage > 0) {
    logCurrentPage--;
    loadLogs();
  }
}

function loadLogsNext(): void {
  logCurrentPage++;
  loadLogs();
}

let logSearchTimeout: any = null;
function debouncedLogSearch(): void {
  clearTimeout(logSearchTimeout);
  logSearchTimeout = setTimeout(() => {
    logCurrentPage = 0;
    loadLogs();
  }, 300);
}

function initLogViewer(): void {
  // Load settings and initial logs
  loadLogSettings();
  loadLogs();
  updateLogSourceFilter();

  // Auto-refresh every 10 seconds when Logs tab is visible
  document.getElementById('logs-tab')?.addEventListener('shown.bs.tab', () => {
    logRefreshInterval = setInterval(() => {
      loadLogs();
    }, 10000);
    (document.getElementById('log-auto-refresh-status') as HTMLElement).textContent = 'Auto-refresh: on';
  });

  document.getElementById('logs-tab')?.addEventListener('hidden.bs.tab', () => {
    if (logRefreshInterval) {
      clearInterval(logRefreshInterval);
      logRefreshInterval = null;
    }
    (document.getElementById('log-auto-refresh-status') as HTMLElement).textContent = 'Auto-refresh: off';
  });
}

// ---- AUDIT VIEWER ----
let auditCurrentPage = 0;
const auditPageSize = 50;
let auditTotal = 0;

function formatAuditTimestamp(ts: string): string {
  try {
    return new Date(ts).toLocaleString();
  } catch (e) {
    return ts;
  }
}

function auditBadgeHtml(outcome: string): string {
  const cls = outcome === 'success' ? 'text-success' : outcome === 'denied' ? 'text-warning' : 'text-danger';
  return '<span class="fw-semibold ' + cls + '">' + escapeHtml(outcome || '') + '</span>';
}

function auditField(id: string): string {
  const el = document.getElementById(id) as HTMLInputElement | HTMLSelectElement | null;
  return el ? el.value.trim() : '';
}

async function loadAudit(): Promise<void> {
  const params = new URLSearchParams();
  params.set('limit', String(auditPageSize));
  params.set('offset', String(auditCurrentPage * auditPageSize));
  const fields: [string, string][] = [
    ['audit-filter-actor', 'actor'],
    ['audit-filter-action', 'action'],
    ['audit-filter-entity-type', 'entity_type'],
    ['audit-filter-entity-id', 'entity_id'],
    ['audit-filter-ip', 'ip'],
    ['audit-filter-status', 'status'],
    ['audit-filter-from', 'from'],
    ['audit-filter-to', 'to'],
  ];
  for (const [id, name] of fields) {
    const v = auditField(id);
    if (v) params.set(name, v);
  }

  const tbody = document.getElementById('audit-list');
  const countEl = document.getElementById('audit-count');
  try {
    const res = await fetch('/api/audit?' + params.toString());
    if (!res.ok) throw new Error('request failed');
    const data = await res.json();
    auditTotal = Number(data.total || 0);
    const entries: any[] = data.entries || [];
    if (countEl) countEl.textContent = '(' + auditTotal + ')';
    if (!tbody) return;

    if (!entries.length) {
      tbody.innerHTML = '<tr><td colspan="8" class="text-center text-muted py-4"><i class="fa-solid fa-inbox me-2" aria-hidden="true"></i>No audit entries found</td></tr>';
    } else {
      tbody.innerHTML = entries.map((entry: any) => {
        const metaStr = entry.metadata && Object.keys(entry.metadata).length
          ? '<pre>' + escapeHtml(JSON.stringify(entry.metadata, null, 2)) + '</pre>'
          : '';
        const detailsId = 'audit-detail-' + entry.id;
        const actor = escapeHtml(entry.actor_username || '(anonymous)')
          + (entry.actor_role ? ' <span class="text-muted">(' + escapeHtml(entry.actor_role) + ')</span>' : '')
          + (entry.actor_type ? '<div class="text-muted" style="font-size:0.7rem">' + escapeHtml(entry.actor_type) + (entry.actor_id ? ' #' + escapeHtml(entry.actor_id) : '') + '</div>' : '');
        const ipAuth = escapeHtml(entry.ip || '—') + '<div class="text-muted" style="font-size:0.7rem">' + escapeHtml(entry.auth_method || '') + '</div>';
        const entity = escapeHtml(entry.entity_type || '') + (entry.entity_id ? ' #' + escapeHtml(entry.entity_id) : '');
        const ua = entry.user_agent ? '<div class="text-muted mt-1" style="font-size:0.7rem">UA: ' + escapeHtml(entry.user_agent) + '</div>' : '';
        return '<tr>'
          + '<td class="small text-muted font-monospace" style="font-size:0.75rem">' + formatAuditTimestamp(entry.created_at) + '</td>'
          + '<td class="small">' + actor + '</td>'
          + '<td class="small font-monospace" style="font-size:0.75rem">' + ipAuth + '</td>'
          + '<td class="small font-monospace" style="font-size:0.75rem">' + escapeHtml(entry.action) + '</td>'
          + '<td class="small">' + entity + '</td>'
          + '<td class="small">' + escapeHtml(entry.summary) + '</td>'
          + '<td>' + auditBadgeHtml(entry.outcome) + '</td>'
          + '<td>' + (metaStr
            ? '<span class="log-detail-toggle" onclick="toggleAuditDetail(\'' + detailsId + '\')"><i class="fa-solid fa-caret-right me-1" aria-hidden="true"></i>Details</span>'
            : '<span class="text-muted small">—</span>') + '</td>'
          + '</tr>'
          + (metaStr ? '<tr id="' + detailsId + '" class="log-metadata"><td colspan="8" class="p-0"><div class="p-2">' + metaStr + ua + '</div></td></tr>' : '');
      }).join('');
    }
    updateAuditPagination();
  } catch (e) {
    if (tbody) tbody.innerHTML = '<tr><td colspan="8" class="text-center text-danger py-4">Failed to load audit entries</td></tr>';
  }
}

function toggleAuditDetail(id: string): void {
  const row = document.getElementById(id);
  if (row) row.classList.toggle('show');
}

function updateAuditPagination(): void {
  const pagination = document.getElementById('audit-pagination');
  if (!pagination) return;
  pagination.style.display = '';
  const prevBtn = document.getElementById('audit-prev-btn') as HTMLButtonElement;
  const nextBtn = document.getElementById('audit-next-btn') as HTMLButtonElement;
  if (prevBtn) prevBtn.disabled = auditCurrentPage === 0;
  if (nextBtn) nextBtn.disabled = (auditCurrentPage + 1) * auditPageSize >= auditTotal;
  const pageInfo = document.getElementById('audit-page-info');
  if (pageInfo) {
    const start = auditTotal === 0 ? 0 : auditCurrentPage * auditPageSize + 1;
    const end = Math.min(auditTotal, (auditCurrentPage + 1) * auditPageSize);
    pageInfo.textContent = 'Showing ' + start + '–' + end + ' of ' + auditTotal + ' (page ' + (auditCurrentPage + 1) + ')';
  }
}

function applyAuditFilters(): void {
  auditCurrentPage = 0;
  loadAudit();
}

function loadAuditPrev(): void {
  if (auditCurrentPage > 0) {
    auditCurrentPage--;
    loadAudit();
  }
}

function loadAuditNext(): void {
  if ((auditCurrentPage + 1) * auditPageSize < auditTotal) {
    auditCurrentPage++;
    loadAudit();
  }
}

function initAuditViewer(): void {
  document.getElementById('audit-tab')?.addEventListener('shown.bs.tab', () => {
    loadAudit();
  });
}

init();

(window as any).logout = logout;
(window as any).loadEvents = loadEvents;
(window as any).loadPersons = loadPersons;
(window as any).openEventModal = openEventModal;
(window as any).editEvent = editEvent;
(window as any).deleteEvent = deleteEvent;
(window as any).showPersonEvents = showPersonEvents;
(window as any).clearPersonFilter = clearPersonFilter;
(window as any).openMilestones = openMilestones;
(window as any).closeMilestones = closeMilestones;
(window as any).openPersonModal = openPersonModal;
(window as any).deletePerson = deletePerson;
(window as any).useMyLocation = useMyLocation;
(window as any).clearEventLocation = clearEventLocation;
(window as any).toggleAdminTheme = toggleAdminTheme;
(window as any).openCamera = openCamera;
(window as any).sendMemoriesNow = sendMemoriesNow;
(window as any).loadMemories = loadMemories;
(window as any).testGotify = testGotify;
(window as any).testPush = testPush;
(window as any).testImmich = testImmich;
(window as any).loadImmichMemories = loadImmichMemories;
(window as any).importSelectedImmichMemories = importSelectedImmichMemories;
(window as any).toggleSelectAllImmich = toggleSelectAllImmich;
(window as any).testBGG = testBGG;
(window as any).syncBGG = syncBGG;
(window as any).loadBGGConfig = loadBGGConfig;
(window as any).testEmailConfig = testEmailConfig;
(window as any).createBackup = createBackup;
(window as any).openUserModal = openUserModal;
(window as any).deleteAdminUser = deleteAdminUser;
(window as any).fetchEventWeather = fetchEventWeather;
(window as any).autoTagEvent = autoTagEvent;
(window as any).showInlinePersonForm = showInlinePersonForm;
(window as any).saveInlinePerson = saveInlinePerson;
(window as any).hideInlinePersonForm = hideInlinePersonForm;
(window as any).toggleEventPerson = toggleEventPerson;
(window as any).clearEventPeople = clearEventPeople;
(window as any).clearEventMedia = clearEventMedia;
(window as any).applyLocationSuggestion = applyLocationSuggestion;
(window as any).dismissLocationSuggestion = dismissLocationSuggestion;
(window as any).clearPersonAvatar = clearPersonAvatar;
(window as any).selectAutocomplete = selectAutocomplete;
(window as any).addTag = addTag;
(window as any).removeTag = removeTag;
(window as any).loadTags = loadTags;
function loadTrash(): void {
  fetch('/api/events/trash', { credentials: 'same-origin' })
    .then(r => r.json())
    .then((events: any[]) => {
      const list = document.getElementById('trash-list');
      if (!list) return;
      if (events.length === 0) {
        list.innerHTML = '<div class="text-muted py-4 text-center"><i class="fa-solid fa-trash-can me-2"></i>Trash is empty</div>';
        return;
      }
      let html = '<div class="table-responsive"><table class="table table-sm"><thead><tr><th>Title</th><th>Date</th><th>Deleted</th><th>Actions</th></tr></thead><tbody>';
      for (const e of events) {
        html += '<tr><td class="fw-medium">' + escapeHtml(e.title) + '</td><td>' + e.date + '</td><td class="text-muted small">' + (e.deleted_at ? new Date(e.deleted_at).toLocaleString() : '') + '</td>'
          + '<td><button class="btn btn-sm btn-outline-success me-1" onclick="restoreEvent(' + e.id + ')"><i class="fa-solid fa-rotate-left"></i> Restore</button>'
          + '<button class="btn btn-sm btn-outline-danger" onclick="permanentDelete(' + e.id + ')"><i class="fa-solid fa-xmark"></i> Delete</button></td></tr>';
      }
      html += '</tbody></table></div>';
      list.innerHTML = html;
    })
    .catch(() => {
      const list = document.getElementById('trash-list');
      if (list) list.innerHTML = '<div class="text-danger py-4 text-center">Failed to load trash</div>';
    });
}

function restoreEvent(id: number): void {
  fetch('/api/events/restore', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ ids: [id] }),
    credentials: 'same-origin',
  }).then(r => r.json()).then(() => loadTrash());
}

function permanentDelete(id: number): void {
  if (!confirm('Permanently delete this event?')) return;
  fetch('/api/events/batch', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    body: JSON.stringify({ ids: [id], action: 'permanent_delete' }),
    credentials: 'same-origin',
  }).then(r => r.json()).then(() => loadTrash());
}

function emptyTrash(): void {
  if (!confirm('Permanently delete ALL trashed events?')) return;
  fetch('/api/events/empty-trash', {
    method: 'POST',
    headers: csrfHeaders('application/json'),
    credentials: 'same-origin',
  }).then(r => r.json()).then(() => loadTrash());
}

(window as any).loadTrash = loadTrash;
(window as any).toggleSealFields = toggleSealFields;
(window as any).restoreEvent = restoreEvent;
(window as any).permanentDelete = permanentDelete;
(window as any).emptyTrash = emptyTrash;
(window as any).filterEventsByTag = filterEventsByTag;
(window as any).filterPersonSelect = filterPersonSelect;
(window as any).debouncedSearch = debouncedSearch;
(window as any).applyFilters = applyFilters;
(window as any).updateUploadField = updateUploadField;
(window as any).openTemplateModal = openTemplateModal;
(window as any).editTemplate = editTemplate;
(window as any).deleteTemplate = deleteTemplate;
(window as any).openCollectionModal = openCollectionModal;
(window as any).editCollection = editCollection;
(window as any).deleteCollection = deleteCollection;
(window as any).addEventToCollection = addEventToCollection;
(window as any).loadCollections = loadCollections;
(window as any).toggleFav = toggleFav;
(window as any).toggleSelectAllEvents = toggleSelectAllEvents;
(window as any).updateBatchButton = updateBatchButton;
(window as any).batchDelete = batchDelete;
(window as any).batchAddTags = batchAddTags;
(window as any).batchSetPerson = batchSetPerson;
(window as any).filterByCollection = filterByCollection;
(window as any).loadLogs = loadLogs;
(window as any).saveLogSeverity = saveLogSeverity;
(window as any).clearAllLogs = clearAllLogs;
(window as any).loadLogsPrev = loadLogsPrev;
(window as any).loadLogsNext = loadLogsNext;
(window as any).debouncedLogSearch = debouncedLogSearch;
(window as any).toggleLogDetail = toggleLogDetail;
(window as any).loadAudit = loadAudit;
(window as any).applyAuditFilters = applyAuditFilters;
(window as any).loadAuditPrev = loadAuditPrev;
(window as any).loadAuditNext = loadAuditNext;
(window as any).toggleAuditDetail = toggleAuditDetail;

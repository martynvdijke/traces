export {};
declare const L: any;
import { escapeHtml } from "./shared/format.js";
import { MAP_TILE_URL, MAP_TILE_OPTS } from "./shared/map.js";

let mapInstance: any = null;
let clusterGroup: any = null;
let markerList: any[] = [];
let visibleEvents: any[] = [];
let mapEventsData: any[] = [];

function initMap(): void {
  mapInstance = L.map('map').setView([40.7128, -74.0060], 5);
  L.tileLayer(MAP_TILE_URL, MAP_TILE_OPTS).addTo(mapInstance);
  const filterInput = document.getElementById('location-filter') as HTMLInputElement;
  if (filterInput) {
    filterInput.addEventListener('input', () => {
      applyLocationFilter(filterInput.value.trim());
    });
  }
  loadMapData();
}

function applyLocationFilter(query: string): void {
  if (!query) {
    visibleEvents = mapEventsData.slice();
  } else {
    visibleEvents = mapEventsData.filter((event: any) =>
      (event.location || '').toLowerCase().includes(query.toLowerCase())
    );
  }
  renderMarkers();
  renderEventList();
}

async function loadMapData(): Promise<void> {
  try {
    const res = await fetch('/api/map');
    const data = await res.json();
    mapEventsData = data.features || [];
    visibleEvents = mapEventsData.slice();
    renderMarkers();
    renderEventList();
  } catch (err) {
    console.error('Failed to load map data:', err);
    const list = document.getElementById('event-list');
    if (list) list.innerHTML = '<div class="empty-state"><i class="fa-solid fa-triangle-exclamation"></i><p>Failed to load map data</p></div>';
  }
}

function renderMarkers(): void {
  if (clusterGroup) clusterGroup.clearLayers();
  markerList = [];
  if (visibleEvents.length === 0) return;

  const mediaIcons: Record<string, any> = {
    image: L.divIcon({ className: 'map-marker-icon', html: '<div style="background:#B5452B;color:white;width:28px;height:28px;border-radius:50%;display:flex;align-items:center;justify-content:center;font-size:14px;box-shadow:0 2px 6px rgba(0,0,0,0.3)"><i class="fa-solid fa-image"></i></div>', iconSize: [28, 28], iconAnchor: [14, 14] }),
    video: L.divIcon({ className: 'map-marker-icon', html: '<div style="background:#ef4444;color:white;width:28px;height:28px;border-radius:50%;display:flex;align-items:center;justify-content:center;font-size:14px;box-shadow:0 2px 6px rgba(0,0,0,0.3)"><i class="fa-solid fa-video"></i></div>', iconSize: [28, 28], iconAnchor: [14, 14] }),
    audio: L.divIcon({ className: 'map-marker-icon', html: '<div style="background:#f59e0b;color:white;width:28px;height:28px;border-radius:50%;display:flex;align-items:center;justify-content:center;font-size:14px;box-shadow:0 2px 6px rgba(0,0,0,0.3)"><i class="fa-solid fa-music"></i></div>', iconSize: [28, 28], iconAnchor: [14, 14] }),
    default: L.divIcon({ className: 'map-marker-icon', html: '<div style="background:#6b7280;color:white;width:28px;height:28px;border-radius:50%;display:flex;align-items:center;justify-content:center;font-size:14px;box-shadow:0 2px 6px rgba(0,0,0,0.3)"><i class="fa-solid fa-location-dot"></i></div>', iconSize: [28, 28], iconAnchor: [14, 14] })
  };

  const bounds: [number, number][] = [];
  const markers: any[] = [];
  visibleEvents.forEach((event: any) => {
    if (typeof event.latitude !== 'number' || typeof event.longitude !== 'number') return;
    const icon = mediaIcons[event.media_type] || mediaIcons.default;
    const marker = L.marker([event.latitude, event.longitude], { icon: icon });
    let mediaHtml = '';
    if (event.media_url) {
      if (event.media_type === 'image') {
        mediaHtml = '<img src="' + escapeHtml(event.thumbnail || event.media_url) + '" style="max-width:200px;border-radius:4px;margin-top:8px" alt="' + escapeHtml(event.title) + '">';
      } else if (event.media_type === 'video') {
        mediaHtml = event.thumbnail
          ? '<img src="' + escapeHtml(event.thumbnail) + '" style="max-width:200px;border-radius:4px;margin-top:8px" alt="' + escapeHtml(event.title) + '">'
          : '<video controls style="max-width:200px;border-radius:4px;margin-top:8px" src="' + escapeHtml(event.media_url) + '"></video>';
      } else {
        mediaHtml = '<audio controls style="margin-top:8px" src="' + escapeHtml(event.media_url) + '"></audio>';
      }
    }
    marker.bindPopup('<div style="min-width:150px"><strong>' + escapeHtml(event.title) + '</strong><br><small style="color:#B5452B">' + escapeHtml(event.date) + '</small><br><small>' + escapeHtml(event.location || '') + '</small>' + (event.description ? '<p style="margin-top:4px;font-size:0.85rem">' + escapeHtml(event.description) + '</p>' : '') + mediaHtml + '</div>');
    markers.push(marker);
    markerList.push(marker);
    bounds.push([event.latitude, event.longitude]);
  });

  if (markers.length === 0) return;
  clusterGroup = L.markerClusterGroup({ chunkedLoading: true, maxClusterRadius: 40 });
  clusterGroup.addLayers(markers);
  mapInstance.addLayer(clusterGroup);

  if (bounds.length > 0) mapInstance.fitBounds(bounds, { padding: [50, 50], maxZoom: 12 });
  // Deep-link focus from ?lat=&lng=&zoom= or ?id= (canonical map share target)
  applyMapDeepLink();
}

function applyMapDeepLink(): void {
  try {
    const params = new URLSearchParams(window.location.search);
    const lat = parseFloat(params.get('lat') || '');
    const lng = parseFloat(params.get('lng') || '');
    const id = params.get('id');
    const zoom = parseInt(params.get('zoom') || '14', 10);
    if (!isNaN(lat) && !isNaN(lng)) {
      mapInstance.setView([lat, lng], isNaN(zoom) ? 14 : zoom, { animate: true });
      // if an event id is also given, try to open its popup
      if (id) {
        const idx = visibleEvents.findIndex((ev: any) => String(ev.id ?? ev.properties?.id ?? '') === id || String((ev as any).id) === id);
        if (idx >= 0) setTimeout(() => focusEvent(idx), 350);
      }
      return;
    }
    if (id) {
      const idx = visibleEvents.findIndex((ev: any) => String(ev.id ?? ev.properties?.id ?? '') === id);
      if (idx >= 0) setTimeout(() => focusEvent(idx), 350);
    }
  } catch (_) {}
}

function renderEventList(): void {
  const list = document.getElementById('event-list');
  if (!list) return;
  if (visibleEvents.length === 0) {
    list.innerHTML = '<div class="empty-state"><i class="fa-solid fa-map-marker-alt"></i><p>No events with location data</p><small>Add latitude and longitude to events in the admin panel to see them here.</small></div>';
    return;
  }
  list.innerHTML = visibleEvents.map((event: any, index: number) =>
    '<div class="event-marker-item" role="button" tabindex="0" onclick="focusEvent(' + index + ')" onkeydown="eventListItemKeydown(event, ' + index + ')" aria-label="Show ' + escapeHtml(event.title) + ' on the map">' +
    '<div class="date"><i class="fa-solid fa-calendar me-1" aria-hidden="true"></i>' + escapeHtml(event.date) + '</div>' +
    '<div class="title">' + escapeHtml(event.title) + '</div>' +
    '<div class="location"><i class="fa-solid fa-location-dot me-1" aria-hidden="true"></i>' + escapeHtml(event.location || 'Unknown') + '</div>' +
    (event.media_type ? '<span class="badge bg-secondary" style="font-size:0.7rem">' + escapeHtml(event.media_type) + '</span>' : '') +
    '</div>'
  ).join('');
}

function eventListItemKeydown(e: KeyboardEvent, index: number): void {
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault();
    focusEvent(index);
  }
}

function focusEvent(index: number): void {
  const event = visibleEvents[index];
  const marker = markerList[index];
  if (!event || !marker) return;
  if (typeof event.latitude === 'number' && typeof event.longitude === 'number') {
    mapInstance.setView([event.latitude, event.longitude], 14, { animate: true });
    if (clusterGroup && typeof clusterGroup.zoomToShowLayer === 'function') {
      clusterGroup.zoomToShowLayer(marker, () => marker.openPopup());
    } else {
      marker.openPopup();
    }
  }
}

initMap();

(window as any).focusEvent = focusEvent;
(window as any).eventListItemKeydown = eventListItemKeydown;

import { MAP_TILE_URL, MAP_TILE_OPTS } from "./map.js";

export interface LatLng {
  lat: number;
  lng: number;
}

export interface CoordValidation {
  ok: boolean;
  lat: number | null;
  lng: number | null;
  error: string;
}

/** Read a coordinate typed by hand. Returns null for blank or non-numeric input. */
export function parseCoordValue(raw: string): number | null {
  const text = (raw || '').trim();
  if (!text) return null;
  const value = Number(text.replace(',', '.'));
  return Number.isFinite(value) ? value : null;
}

/** Accept a single typed number, or blank / half-filled fields while editing. */
export function validateCoordinates(latRaw: string, lngRaw: string): CoordValidation {
  const latText = (latRaw || '').trim();
  const lngText = (lngRaw || '').trim();
  if (!latText && !lngText) return { ok: true, lat: null, lng: null, error: '' };
  if (!latText || !lngText) {
    return { ok: false, lat: null, lng: null, error: 'Add both latitude and longitude, or clear both.' };
  }
  const lat = parseCoordValue(latText);
  const lng = parseCoordValue(lngText);
  if (lat === null || lng === null) {
    return { ok: false, lat: null, lng: null, error: 'Coordinates must be numbers, for example 40.7580 and -73.9855.' };
  }
  if (lat < -90 || lat > 90) {
    return { ok: false, lat, lng, error: 'Latitude must be between -90 and 90.' };
  }
  if (lng < -180 || lng > 180) {
    return { ok: false, lat, lng, error: 'Longitude must be between -180 and 180.' };
  }
  return { ok: true, lat, lng, error: '' };
}

/** Coordinates stored on an event, when both are finite numbers. */
export function eventCoords(event: any): LatLng | null {
  if (!event) return null;
  const lat = typeof event.latitude === 'number' ? event.latitude : null;
  const lng = typeof event.longitude === 'number' ? event.longitude : null;
  if (lat === null || lng === null || !Number.isFinite(lat) || !Number.isFinite(lng)) return null;
  return { lat, lng };
}

/** Compact, human-readable coordinate pair, e.g. "38.7223, -9.1393". */
export function formatCoordinates(lat: number, lng: number): string {
  const northSouth = lat >= 0 ? 'N' : 'S';
  const eastWest = lng >= 0 ? 'E' : 'W';
  return `${Math.abs(lat).toFixed(4)}° ${northSouth}, ${Math.abs(lng).toFixed(4)}° ${eastWest}`;
}

/** Value for an input: at most six decimals, no trailing zeros. */
export function coordInputValue(value: number): string {
  return String(Number(value.toFixed(6)));
}

/** Ask the browser for the current position, with friendly error text. */
export function getCurrentPosition(): Promise<LatLng> {
  return new Promise((resolve, reject) => {
    if (!('geolocation' in navigator)) {
      reject(new Error('Location is not supported by this browser.'));
      return;
    }
    navigator.geolocation.getCurrentPosition(
      (pos) => resolve({ lat: pos.coords.latitude, lng: pos.coords.longitude }),
      (err) => {
        const messages: Record<number, string> = {
          1: 'Location permission was denied. Allow it in your browser, or drop the pin on the map.',
          2: 'Your location is not available right now.',
          3: 'Finding your location took too long. Try again or drop the pin on the map.'
        };
        reject(new Error(messages[err.code] || 'Could not determine your location.'));
      },
      { enableHighAccuracy: true, timeout: 10000 }
    );
  });
}

/** Turn coordinates into a short place name. Returns '' when the lookup fails. */
export async function reverseGeocode(lat: number, lng: number): Promise<string> {
  try {
    const res = await fetch(
      `https://nominatim.openstreetmap.org/reverse?format=jsonv2&lat=${lat}&lon=${lng}`,
      { headers: { 'Accept-Language': 'en' } }
    );
    if (!res.ok) return '';
    const data = await res.json();
    if (!data || !data.display_name) return '';
    return String(data.display_name).split(',').slice(0, 3).join(',').trim();
  } catch (_) {
    return '';
  }
}

export interface LocationPickerOptions {
  mapId: string;
  latInputId: string;
  lngInputId: string;
  hintId?: string;
  hintText?: string;
  onChange?: (coords: LatLng | null) => void;
}

/**
 * A map + two coordinate inputs kept in sync: click the map to drop a pin,
 * drag the pin to fine-tune, or type coordinates. Shared by the admin event
 * modal and the timeline location editor so both behave the same.
 */
export class LocationPicker {
  private map: any = null;
  private marker: any = null;
  private opts: LocationPickerOptions;
  private mapEl: HTMLElement | null;
  private latInput: HTMLInputElement | null;
  private lngInput: HTMLInputElement | null;
  private hintEl: HTMLElement | null;
  private hintText: string;

  constructor(opts: LocationPickerOptions) {
    this.opts = opts;
    this.hintText = opts.hintText || 'Click the map to drop a pin, drag it to adjust, or type coordinates.';
    this.mapEl = document.getElementById(opts.mapId);
    this.latInput = document.getElementById(opts.latInputId) as HTMLInputElement | null;
    this.lngInput = document.getElementById(opts.lngInputId) as HTMLInputElement | null;
    this.hintEl = opts.hintId ? document.getElementById(opts.hintId) : null;
    this.latInput?.addEventListener('input', () => this.syncFromInputs());
    this.lngInput?.addEventListener('input', () => this.syncFromInputs());
  }

  private leaflet(): any {
    return (window as any).L || (globalThis as any).L;
  }

  private pinIcon(): any {
    const L = this.leaflet();
    if (!L) return undefined;
    return L.divIcon({
      className: 'location-pin-icon',
      html: '<span class="location-pin"><i class="fa-solid fa-location-dot" aria-hidden="true"></i></span>',
      iconSize: [32, 36],
      iconAnchor: [16, 34],
      popupAnchor: [0, -32]
    });
  }

  /** Create the Leaflet map on first use (the container must be visible). */
  ensureMap(): any {
    if (this.map) return this.map;
    const L = this.leaflet();
    if (!L || !this.mapEl) {
      if (this.mapEl && !L) {
        this.mapEl.innerHTML = '<div class="location-map-fallback">Map preview is unavailable right now. You can still type coordinates.</div>';
      }
      return null;
    }
    try {
      this.map = L.map(this.mapEl, { scrollWheelZoom: false }).setView([20, 0], 2);
      L.tileLayer(MAP_TILE_URL, MAP_TILE_OPTS).addTo(this.map);
      this.map.on('click', (e: any) => {
        this.setCoords(e.latlng.lat, e.latlng.lng, { pan: false });
      });
      // Only enable wheel zoom after the user interacts with the map, so the
      // page keeps scrolling normally.
      this.map.on('focus', () => { try { this.map.scrollWheelZoom.enable(); } catch (_) {} });
      this.map.on('blur', () => { try { this.map.scrollWheelZoom.disable(); } catch (_) {} });
      this.mapEl.addEventListener('click', () => { try { this.map.scrollWheelZoom.enable(); } catch (_) {} });
    } catch (_) {
      this.map = null;
    }
    this.refreshVisualState();
    return this.map;
  }

  /** Place or move the pin and mirror it into the coordinate inputs. */
  setCoords(lat: number, lng: number, opts: { writeInputs?: boolean; pan?: boolean; zoom?: number } = {}): void {
    if (!Number.isFinite(lat) || !Number.isFinite(lng)) return;
    if (lat < -90 || lat > 90 || lng < -180 || lng > 180) return;
    if (opts.writeInputs !== false) {
      if (this.latInput) this.latInput.value = coordInputValue(lat);
      if (this.lngInput) this.lngInput.value = coordInputValue(lng);
    }
    const map = this.ensureMap();
    if (map) {
      const L = this.leaflet();
      if (this.marker) {
        this.marker.setLatLng([lat, lng]);
      } else if (L) {
        this.marker = L.marker([lat, lng], {
          draggable: true,
          icon: this.pinIcon(),
          title: 'Event location pin',
          alt: 'Event location pin'
        }).addTo(map);
        this.marker.on('dragend', () => {
          if (!this.marker) return;
          const pos = this.marker.getLatLng();
          this.setCoords(pos.lat, pos.lng, { pan: false });
        });
      }
      if (opts.zoom) {
        map.setView([lat, lng], opts.zoom, { animate: false });
      } else if (opts.pan !== false && !map.getBounds().contains([lat, lng])) {
        map.panTo([lat, lng], { animate: true });
      }
    }
    this.hideHintOverride();
    this.refreshVisualState();
    this.opts.onChange?.({ lat, lng });
  }

  /** Remove the pin and both coordinate inputs. */
  clear(opts: { keepView?: boolean } = {}): void {
    if (this.latInput) this.latInput.value = '';
    if (this.lngInput) this.lngInput.value = '';
    this.removeMarker();
    if (!opts.keepView && this.map) this.map.setView([20, 0], 2, { animate: false });
    this.hideHintOverride();
    this.refreshVisualState();
    this.opts.onChange?.(null);
  }

  getCoords(): LatLng | null {
    const result = validateCoordinates(this.latInput?.value || '', this.lngInput?.value || '');
    if (!result.ok || result.lat === null || result.lng === null) return null;
    return { lat: result.lat, lng: result.lng };
  }

  /** Reflect coordinates loaded from an event without touching the hint copy. */
  loadCoords(coords: LatLng | null): void {
    this.ensureMap();
    if (!coords) {
      this.clear({ keepView: false });
      return;
    }
    this.setCoords(coords.lat, coords.lng, { zoom: 12 });
  }

  /** Explicit message in the hint line (errors, "Locating…", etc.). */
  setHint(message: string, kind: 'muted' | 'error' | 'success' = 'muted'): void {
    if (!this.hintEl) return;
    this.hintEl.textContent = message;
    this.hintEl.classList.toggle('is-error', kind === 'error');
    this.hintEl.classList.toggle('is-success', kind === 'success');
    this.hintEl.dataset.override = 'true';
  }

  private hideHintOverride(): void {
    if (!this.hintEl) return;
    delete this.hintEl.dataset.override;
    this.hintEl.classList.remove('is-error', 'is-success');
  }

  /** Clear any explicit message and return to the live hint. */
  resetHint(): void {
    this.hideHintOverride();
    this.refreshVisualState();
  }

  invalidate(): void {
    if (!this.map) return;
    setTimeout(() => { try { this.map.invalidateSize(); } catch (_) {} }, 60);
    setTimeout(() => { try { this.map.invalidateSize(); } catch (_) {} }, 260);
  }

  private removeMarker(): void {
    if (this.marker && this.map) {
      try { this.map.removeLayer(this.marker); } catch (_) {}
    }
    this.marker = null;
  }

  private syncFromInputs(): void {
    const latRaw = this.latInput?.value || '';
    const lngRaw = this.lngInput?.value || '';
    if (!latRaw.trim() && !lngRaw.trim()) {
      this.removeMarker();
      this.refreshVisualState();
      this.opts.onChange?.(null);
      return;
    }
    const result = validateCoordinates(latRaw, lngRaw);
    if (!result.ok || result.lat === null || result.lng === null) {
      // Partial or invalid typing: leave the pin where it is and explain why.
      if (this.hintEl && !this.hintEl.dataset.override) {
        this.hintEl.textContent = result.error || this.hintText;
        this.hintEl.classList.toggle('is-error', !!(latRaw.trim() && lngRaw.trim()));
      }
      return;
    }
    this.setCoords(result.lat, result.lng, { writeInputs: false, pan: true });
  }

  private refreshVisualState(): void {
    if (this.hintEl && !this.hintEl.dataset.override) {
      const latRaw = this.latInput?.value || '';
      const lngRaw = this.lngInput?.value || '';
      if (!latRaw.trim() && !lngRaw.trim()) {
        this.hintEl.textContent = this.hintText;
        this.hintEl.classList.remove('is-error', 'is-success');
        return;
      }
      const result = validateCoordinates(latRaw, lngRaw);
      if (result.ok && result.lat !== null && result.lng !== null) {
        this.hintEl.textContent = 'Pinned at ' + formatCoordinates(result.lat, result.lng);
        this.hintEl.classList.remove('is-error');
        this.hintEl.classList.add('is-success');
      } else {
        this.hintEl.textContent = result.error || this.hintText;
        this.hintEl.classList.remove('is-success');
        this.hintEl.classList.add('is-error');
      }
    }
  }
}

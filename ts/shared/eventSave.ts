/**
 * POST /api/events replaces every field it understands on an existing event.
 * Build the payload from the stored event so edits to one thing (location,
 * title, ...) never wipe favorites, visibility, thumbnails or people.
 */
export function buildEventSavePayload(existing: any, overrides: Record<string, any> = {}): Record<string, any> {
  const src = existing || {};
  const personIds: number[] = Array.isArray(src.person_ids) && src.person_ids.length
    ? src.person_ids.map(Number).filter((id: number) => !!id)
    : Array.isArray(src.people) && src.people.length
      ? src.people.map((p: any) => Number(p && p.id)).filter((id: number) => !!id)
      : src.person_id
        ? [Number(src.person_id)]
        : [];

  // A sealed capsule must keep its future reveal time. An already revealed
  // one must not send its past reveal_at back (the API rejects past dates).
  const revealAt = typeof src.reveal_at === 'string' && src.reveal_at && !src.revealed_at
    && !Number.isNaN(new Date(src.reveal_at).getTime())
    && new Date(src.reveal_at).getTime() > Date.now()
    ? src.reveal_at
    : '';

  const payload: Record<string, any> = {
    id: typeof src.id === 'number' ? src.id : 0,
    title: src.title || '',
    description: src.description || '',
    date: src.date || '',
    start_time: src.start_time || '',
    end_time: src.end_time || '',
    location: src.location || '',
    person_ids: personIds,
    person_id: personIds.length ? personIds[0] : 0,
    media_type: src.media_type || 'image',
    media_url: src.media_url || '',
    thumbnail: src.thumbnail || '',
    media_caption: src.media_caption || '',
    tags: src.tags || '',
    sort_order: typeof src.sort_order === 'number' ? src.sort_order : 0,
    is_public: !!src.is_public,
    is_favorite: !!src.is_favorite,
    latitude: typeof src.latitude === 'number' && Number.isFinite(src.latitude) ? src.latitude : null,
    longitude: typeof src.longitude === 'number' && Number.isFinite(src.longitude) ? src.longitude : null,
    recurring: src.recurring || '',
    weather_data: src.weather_data || '',
    user_id: typeof src.user_id === 'number' ? src.user_id : 0,
    reveal_at: revealAt
  };

  return Object.assign(payload, overrides);
}

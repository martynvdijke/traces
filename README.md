<p align="center">
  <img src="static/logo.svg" alt="TRACES Logo" width="80" height="80">
</p>

<h1 align="center">TRACES</h1>
<p align="center">
  <em>Your Year in Review — Timeline, Memories &amp; Analytics</em>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat&logo=go" alt="Go">
  <img src="https://img.shields.io/badge/TypeScript-6.0-3178C6?style=flat&logo=typescript" alt="TypeScript">
  <img src="https://img.shields.io/badge/SQLite3-003B57?style=flat&logo=sqlite" alt="SQLite">
  <img src="https://img.shields.io/badge/license-MIT-blue" alt="License">
  <img src="https://img.shields.io/badge/docker-ready-2496ED?style=flat&logo=docker" alt="Docker">
</p>

---

## Features

<table>
<tr>
<td width="50%">

**📅 Timeline** — Alternating event cards with rich media, markdown descriptions, and weather data.

**📊 Activity Graph** — GitHub-style contribution heatmap showing event density throughout the year.

**🖼️ Media Gallery** — Image, video, and audio player with modal viewing and infinite scroll.

**🗺️ Map View** — Interactive Leaflet map with geo-tagged events, colored markers by media type.

</td>
<td width="50%">

**👥 Persons** — Track people with avatars, color coding, bios, and linked events.

**📈 Year Comparison** — Side-by-side stats comparing any two years.

**🔔 Gotify Notifications** — Real-time alerts for new events, uploads, and activity.

**🌙 Dark Mode** — Automatic theme following system preference, with manual toggle.

</td>
</tr>
</table>

## Tech Stack

| Layer | Technology |
|-------|-----------|
| **Backend** | Go 1.26 with Gin framework |
| **Database** | SQLite3 via mattn/go-sqlite3 |
| **Frontend** | TypeScript 6.0, compiled to vanilla JS |
| **UI** | Bootstrap 5, Font Awesome 7 |
| **Maps** | Leaflet.js with OpenStreetMap |
| **Auth** | bcrypt password hashing, CSRF tokens |
| **CI/CD** | GitHub Actions, Playwright E2E tests |

## Quick Start

### Docker (Recommended)

```bash
docker build -t traces .
docker run -d -p 6270:6270 -v traces-data:/db traces
```

Open **[http://localhost:6270](http://localhost:6270)** in your browser.

### Manual Setup

```bash
# Install dependencies
go mod download
npm install

# Build TypeScript frontend
npm run build:ts

# Build the server
go build -o traces-server .

# Run
./traces-server
```

### Development

```bash
# Install dev tools (requires `air` for hot reload)
task dev

# Run Go unit tests
go test -v ./...

# Run E2E tests (starts server automatically)
task test-e2e

# Run all pre-push checks
task prepush
```

> See [AGENTS.md](AGENTS.md) for the full development guide and available tasks.

## First-Time Setup

1. Navigate to `http://localhost:6270`
2. You'll be redirected to `/setup.html`
3. Create your admin username and password
4. Login at `/login.html` to access the admin panel

## Environment Variables

| Variable | Description | Default |
|----------|-------------|---------|
| `PORT` | HTTP port | `6270` |
| `DOCKER` | Run in Docker mode | `false` |
| `TRACES_MCP_TOKEN` | Bearer token for the MCP server (`POST /api/mcp`); when set, grants admin-wide scope | — |
| `PUBLIC_MODE` | Allow unauthenticated access to public events | `false` |
| `GOTIFY_URL` | Gotify server URL for notifications | — |
| `GOTIFY_TOKEN` | Gotify app token | — |
| `GOTIFY_ENABLED` | Enable Gotify notifications | `false` |
| `TRACES_JPEG_QUALITY` | JPEG quality (1–100) for full-size image uploads | `82` |
| `TRACES_NOMINATIM_URL` | Nominatim reverse-geocoding endpoint (blank to disable suggestions) | `https://nominatim.openstreetmap.org/reverse` |
| `OIDC_ENABLED` | Enable OIDC login via Authelia (`true`/`false`); password login stays as fallback | `false` |
| `OIDC_ISSUER_URL` | OIDC issuer, e.g. `https://authelia.vandijke.xyz` | — |
| `OIDC_CLIENT_ID` | OIDC client id registered in Authelia | — |
| `OIDC_CLIENT_SECRET_FILE` | Path to file containing the client secret (preferred; never commit) | — |
| `OIDC_CLIENT_SECRET` | Client secret inline (dev only; prefer `_FILE`) | — |
| `OIDC_REDIRECT_URL` | Callback URL, e.g. `https://traces.vandijke.xyz/api/auth/oidc/callback` | — |
| `OIDC_SCOPES` | Space-separated scopes | `openid email profile groups` |
| `TRACES_PUBLIC_URL` | Public base URL of this instance, e.g. `https://traces.vandijke.xyz`; also decides whether the demo reviewer account is enabled by default | — |
| `LEGAL_CONTROLLER_NAME` | Controller identity rendered on `/privacy`, `/terms` and `/account/delete` | `the operator of this TRACES instance` |
| `LEGAL_CONTROLLER_EMAIL` | Contact address for privacy and deletion requests | `privacy@example.invalid` |
| `LEGAL_CONTROLLER_ADDRESS` | Postal address of the controller | `Not configured by the instance operator` |
| `LEGAL_HOSTING_REGION` | Region where instance data is hosted | `European Union` |
| `DEMO_USER_ENABLED` | Provision a shared Play-review demo account; defaults to `true` only when `TRACES_PUBLIC_URL` host is `traces.vandijke.xyz` | host-dependent |
| `DEMO_USER_USERNAME` | Demo account username | `demo` |
| `DEMO_USER_PASSWORD` | Demo account password | `demo` |
| `DEMO_USER_EMAIL` | Demo account email (not a mailbox) | `demo@traces.local` |
| `DEMO_USER_DISPLAY_NAME` | Demo account display name | `Demo User` |
| `DEMO_USER_SEED_CONTENT` | Seed sample memories when the demo account has none | `true` |

> **Optional runtime dependency — `ffmpeg`:** When `ffmpeg` is on the server `PATH`,
> TRACES generates a poster-frame thumbnail for every uploaded video (used in
> timeline/grid/lightbox previews). Without it, uploads still work and videos
> fall back to the generic video placeholder.

### Observability (OpenTelemetry)

TRACES exports traces, metrics, and logs over OTLP and always attaches a Prometheus
reader at `/metrics`. The following environment variables are read:

| Variable | Effect |
|----------|--------|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Collector endpoint; also implies all signals are enabled unless individually set to `none` |
| `OTEL_TRACES_EXPORTER` | Set to `none` to disable **traces only** |
| `OTEL_METRICS_EXPORTER` | Set to `none` to disable **metrics only** |
| `OTEL_LOGS_EXPORTER` | Set to `none` to disable **logs only** |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `grpc` (default) or `http/protobuf` |
| `OTEL_SERVICE_NAME` | Service name |
| `OTEL_RESOURCE_ATTRIBUTES` | Comma-separated resource attributes |
| `OTEL_TRACES_SAMPLER` | `always_on`, `always_off`, `traceidratio`, `parentbased_*` |
| `OTEL_TRACES_SAMPLER_ARG` | Ratio for the `*traceidratio` samplers |

When `OTEL_EXPORTER_OTLP_ENDPOINT` is empty, each enabled signal writes to its stdout
exporter instead. If an OTLP exporter cannot be constructed, that signal falls back to
stdout rather than aborting initialization. Environment variables take precedence over
the DB-backed `/api/otel/config` settings.

**Not read (unsupported):** per-signal endpoints
(`OTEL_EXPORTER_OTLP_{TRACES,METRICS,LOGS}_ENDPOINT`), OTLP headers, timeouts,
compression, and TLS settings. Only the shared endpoint above is honored.

## Privacy, data deletion and the Play Store

The server exposes three public legal pages and the account deletion/export
endpoints Google Play and the GDPR require:

| Route | Purpose |
|-------|---------|
| `/privacy` | Privacy policy |
| `/terms` | Terms of use |
| `/account/delete` | Public data-deletion page for the Play listing |
| `GET /api/me/export` | Download your own data as JSON |
| `DELETE /api/me` | Delete your account and its media (`{"confirm":"DELETE"}`) |
| `GET`/`PATCH /api/me/privacy` | Read or change the analytics opt-out |

The Android app exposes these under **Settings → Data & privacy** and
**Settings → Legal**, and offers a "Try the demo account" button when the
connected server advertises a demo user.

Before submitting to Google Play, set the `LEGAL_*` variables to the real
controller identity and configure the demo account. The full runbook, data-safety
answers and GDPR checklist live in
[`docs/play-store.md`](docs/play-store.md) and [`docs/legal.md`](docs/legal.md).

## Project Structure

```
traces/
├── main.go                # Go backend (Gin framework)
├── *_test.go              # Go unit tests (split by domain: auth, events, uploads, search, stats, ...)
├── go.mod / go.sum        # Go module dependencies
├── ts/                    # TypeScript source files
│   ├── index.ts           # Timeline page
│   ├── admin.ts           # Admin panel
│   ├── login.ts           # Login page
│   ├── setup.ts           # Setup page
│   ├── map.ts             # Map page
│   └── shared/            # Shared frontend modules (format, api, analytics, map, types)
├── static/                # Static assets served by the app
│   ├── index.html         # Main timeline page
│   ├── admin.html         # Admin management panel
│   ├── map.html           # Standalone map page
│   ├── login.html         # Admin login
│   ├── setup.html         # First-time setup
│   ├── style.css          # Shared styles
│   ├── js/                # Compiled JavaScript (gitignored)
│   │   ├── index.js       # Compiled from ts/index.ts
│   │   ├── admin.js       # Compiled from ts/admin.ts
│   │   └── ...
│   └── images/            # Static images
├── tests/                 # Playwright E2E tests
│   ├── index.spec.ts
│   ├── admin.spec.ts
│   └── features.spec.ts
├── playwright.config.ts   # Playwright configuration
├── tsconfig.json          # TypeScript configuration
├── Taskfile.yml           # Task runner
├── Dockerfile             # Docker build
└── media/                 # Uploaded media files
```

## API Endpoints

| Method | Endpoint | Auth | Description |
|--------|----------|------|-------------|
| `GET` | `/api/events` | No | List events (filter by year/month) |
| `GET` | `/api/events/full` | No | All events with person data |
| `GET` | `/api/events/search` | No | Search events |
| `POST` | `/api/events` | Yes | Create/update event |
| `DELETE` | `/api/events` | Yes | Delete event |
| `POST` | `/api/upload` | Yes | Upload media file |
| `GET` | `/api/stats` | No | Event statistics |
| `GET` | `/api/contributions` | No | Activity heatmap data |
| `GET` | `/api/map` | No | GeoJSON for map |
| `GET` | `/api/persons` | No | List persons |
| `POST` | `/api/persons` | Yes | Create/update person |
| `DELETE` | `/api/persons` | Yes | Delete person |
| `GET`/`POST` | `/api/gotify/config` | Yes | Gotify settings |
| `POST` | `/api/gotify/test` | Yes | Test notification |
| `POST` | `/api/login` | No | Admin login |
| `POST` | `/api/logout` | No | Admin logout |
| `POST` | `/api/mcp` | Bearer | MCP server (Streamable HTTP, JSON-RPC 2.0) |

> **OpenAPI:** `GET /api-docs` returns the single committed OpenAPI document
> (`docs/swagger.json`).
>
> **Breaking (docs endpoints):** the Swagger UI (`/swagger/*any`) and the `/docs`
> redirect have been removed, and `/api-docs` now returns the current generated
> specification instead of the previous stale copy.

## MCP Server

TRACES exposes a [Model Context Protocol](https://modelcontextprotocol.io/)
server over Streamable HTTP at `POST /api/mcp`. It speaks JSON-RPC 2.0 and is
**bearer-only**: cookies, browser sessions, CSRF tokens and OIDC redirects are
not used on this route. Requests with a missing or invalid token receive `401`
with `WWW-Authenticate: Bearer`; non-POST methods receive `405` with
`Allow: POST`.

Set `TRACES_MCP_TOKEN` on the server and send the same value as
`Authorization: Bearer <token>`. The comparison is constant-time. The operator
token maps to the first user for ownership-sensitive reads and has admin scope
across users (sealed capsules and deleted events stay hidden). Optionally,
SHA-256-hashed per-user bearer tokens can be stored in the `api_tokens` table
(`user_id`, `token_hash`, optional `expires_at` / `revoked_at`); such a token is
bound to that user and sees their own private events plus public events, never
another user's private events. The env token is the supported deployment path.

Available read tools:

| Tool | Description |
|------|-------------|
| `list_events` | Visible timeline events with year, month, date range, tag, person, media type, location, sort, limit and offset filters |
| `search_events` | Text search over title, description, location and person name, with the same filters |
| `get_event` | One visible event with its linked people |
| `year_stats` | Visible-event totals, locations, people, media/geo counts and breakdowns by month, media type and year |
| `tag_frequency` | Tag counts across visible events for a year |
| `list_persons` | People associated with visible events, with visible event counts |

Available write tools (same ownership, visibility, admin, capsule and validation
rules as the web API; excluded destructive/system/account/secret operations are
not exposed):

| Tool | Description |
|------|-------------|
| `create_event` / `update_event` / `delete_event` | Create, update and soft-delete events with the caller forced as creator on create, event_people replacement on update, capsule reveal_at validation and owner/admin rules |
| `restore_events` | Restore soft-deleted events owned by the caller (or any as admin) |
| `toggle_favorite` | Toggle favorite state for an owned event (or any as admin) |
| `batch_update_events` | Delete, add tags or set people on owned events (or any as admin); `permanent_delete` and `set_user` are not exposed |
| `save_person` / `delete_person` | Manage global people and unlink them from events |
| `save_collection` / `delete_collection` | Manage global collections |
| `add_event_to_collection` / `remove_event_from_collection` | Link or unlink visible events in a collection |
| `save_template` / `delete_template` / `apply_template` | Manage global templates and create an owned event from one |
| `unseal_capsule` | Open a sealed capsule early (owner or admin) |
| `create_share_link` | Create an expiring share token for owned visible events (or any as admin) |

Limits are clamped (default 50, max 200; offset max 100000), request bodies are
capped at 4 MiB, and JSON-RPC batches are rejected. Responses include both a
JSON text block and `structuredContent`; bearer tokens, share tokens and
passwords are never exposed.

Example OpenCode remote MCP configuration:

```json
{
  "mcp": {
    "servers": {
      "traces": {
        "type": "remote",
        "url": "https://traces.vandijke.xyz/api/mcp",
        "headers": {
          "Authorization": "Bearer {env:TRACES_MCP_TOKEN}"
        },
        "oauth": false,
        "disabled": false
      }
    }
  }
}
```

Export `TRACES_MCP_TOKEN` in the environment where OpenCode runs (the same
secret configured on the TRACES server).

## Philosophy

TRACES is designed to be:

- **Self-contained** — No external dependencies beyond Go and SQLite
- **Simple** — Minimal configuration, batteries included
- **Personal** — Track your life, not just application metrics
- **Beautiful** — Clean timeline, gallery, and map views

## License

MIT

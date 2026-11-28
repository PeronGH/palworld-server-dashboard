[![Publish Docker image](https://github.com/PeronGH/palworld-server-dashboard/actions/workflows/publish-docker-image.yml/badge.svg)](https://github.com/PeronGH/palworld-server-dashboard/actions/workflows/publish-docker-image.yml)

# Palworld Server Dashboard

A self-hosted web dashboard for operating a Palworld dedicated server through the Palworld REST API, shipped as a single Go binary with a statically exported Next.js frontend embedded inside.

Use it to monitor server health, view players, manage moderation actions, send announcements, inspect FPS history, and access a live map from a browser.

## Links

- **Container image:** `ghcr.io/perongh/palworld-server-dashboard:latest`
- **Built-in documentation:** served at `/docs` on any running instance (or browse `content/` in this repository)

## Demo

Run with `DEMO_MODE=1` to use mock Palworld REST API data without connecting to a real server.

## Preview

Sensitive data in the dashboard screenshot below has been blurred.

### Dashboard

![Palworld Server Dashboard screenshot with sensitive data blurred](public/readme/dashboard-preview-redacted.png)

### Login

![Palworld Server Dashboard login screen](public/readme/login-preview.png)

### Live Map

![Palworld Server Dashboard live map screen](public/readme/live-map-preview.png)

## Features

- Server status, uptime, FPS, frame time, player count, and world metrics
- Rolling server-side FPS history
- Online player roster with kick, ban, and unban actions
- Admin announcements and common server-operation controls
- Live map with player positions and optional map markers
- Optional public read-only status page (`/view`) with metrics, live map, and player list
- Admin and limited moderator access tiers
- Built-in server-side FPS history sampler (opt-in via `PALWORLD_FPS_SAMPLER`, no sidecar needed)
- Built-in documentation powered by Nextra

## Quick Start

### Docker Compose

```bash
cp .env.example .env
# edit .env

docker compose pull
docker compose up -d
```

Open:

```text
http://localhost:3000
```

### Local Development

Build and run as a single Go binary with the static Next.js frontend embedded:

```bash
bun install
cp .env.example .env
bun run build:all
./palworld-server-dashboard
```

Or run the Go API and Next.js dev server side-by-side with hot reload:

```bash
bun run dev:api   # Go backend on :3001
bun run dev       # Next.js dev server on :3000 (proxies /api/* to :3001)
```

Open:

```text
http://localhost:3000
```

## Required Configuration

At minimum, configure:

```env
PANEL_INITIAL_ADMIN_PASSWORD=replace-with-a-panel-password
PALWORLD_ADMIN_PASSWORD=replace-with-real-palworld-admin-password
PALWORLD_REST_URL=http://127.0.0.1:8212
```

For Docker, if Palworld runs on the host machine, use:

```env
PALWORLD_REST_URL=http://host.docker.internal:8212
```

See the full configuration guide in the built-in docs at `/docs/configuration/environment-variables` (or [content/configuration/environment-variables.mdx](content/configuration/environment-variables.mdx)).

## Scripts

```bash
bun run dev        # start Next.js frontend dev server (proxies /api/* to :3001)
bun run dev:api    # start Go backend on :3001
bun run build      # build docs search index + static Next.js export into out/
bun run build:go   # compile single Go binary with embedded out/
bun run build:all  # build static frontend + single Go binary
bun run start      # run the compiled single binary
bun run typecheck  # route typegen + TypeScript check
bun run test:go    # run Go backend tests
bun run check      # typecheck + static export + Go tests + binary build
```

## Public Read-Only View (optional)

`/view` is a view-only status page designed to be safe to share: server metrics, the live map, and online players (name and level only). It is **disabled by default** — enable it with:

```env
PUBLIC_VIEW_ENABLED=true
```

It requires no password and grants none: its only data source is `GET /api/public-view`, which serves an allowlisted snapshot (no player IPs, no Steam/user IDs, no world GUID, no settings) and never accepts client input. It is answered from the dashboard's in-memory copy of the game state, so public traffic cannot put load on the game server.

Player names, latency, live positions, last-seen times, and guild base locations are visible to anyone who can reach the page — enable it only if that is acceptable for your community, or set `PUBLIC_VIEW_ANONYMIZE_NAMES=true` to replace names with stable pseudonyms (`Player-3f2a`) while keeping the map and levels public. The admin panel itself remains protected as before; if you expose only `/view` through your reverse proxy, keep `/`, `/api/palworld`, and the other panel routes restricted.

## Security Notice

This is an admin tool for a game server. Do not expose it publicly without additional protection such as VPN, reverse-proxy authentication, SSO, or IP allowlisting. The optional `/view` page (above) is the only surface designed for public exposure.

The browser logs in with a panel password. The real Palworld REST admin password is kept server-side and injected only by the dashboard proxy.

Read the security guide at `/docs/security` (or [content/security.mdx](content/security.mdx)) before production use.

## Documentation

The built-in docs at `/docs` cover installation, configuration, authentication, moderator access, deployment, operations, troubleshooting, and development.

## License

MIT. See [LICENSE](./LICENSE).

This is an unofficial community project, not affiliated with or endorsed by Pocketpair. Palworld, its icon, and the map artwork under `public/palworld-map/` are the property of Pocketpair, Inc. and are not covered by the MIT license.

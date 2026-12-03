[![Publish Docker image](https://github.com/PeronGH/palworld-server-dashboard/actions/workflows/publish-docker-image.yml/badge.svg)](https://github.com/PeronGH/palworld-server-dashboard/actions/workflows/publish-docker-image.yml)

# Palworld Server Dashboard

A self-hosted web dashboard for a Palworld dedicated server, built on the Palworld REST API and shipped as a single Go binary with a statically exported Next.js frontend embedded.

Behind a panel password it shows server metrics, FPS history, the player roster with kick/ban/unban, player join/leave activity and a live map with guild bases, and it sends announcements, saves the world and shuts the server down. `/view` is a public read-only status page.

## Usage

```yaml
services:
  dashboard:
    image: ghcr.io/perongh/palworld-server-dashboard:latest
    restart: unless-stopped
    ports:
      - "127.0.0.1:3000:3000"
    environment:
      PALWORLD_REST_URL: http://palworld:8212
      PALWORLD_ADMIN_PASSWORD: <AdminPassword from PalWorldSettings.ini>
      PANEL_INITIAL_ADMIN_PASSWORD: <panel login password>
      RATE_LIMIT_TRUST_PROXY: "true"
    volumes:
      - dashboard-data:/app/data

volumes:
  dashboard-data:
```

- `PANEL_INITIAL_ADMIN_PASSWORD` seeds the panel login on first run only; change it afterwards from the settings dialog.
- `RATE_LIMIT_TRUST_PROXY=true` makes the login rate limiter use `X-Real-IP` / `X-Forwarded-For`. Set it only behind a reverse proxy you control.
- `/app/data` holds the panel password hash, FPS history and player activity.
- Guild bases on the map need the game server started with `-enable-gamedata-api`.

`/view` and `/api/public-view` need no password and show player names, levels, latency, positions, last-seen times and guild base locations to anyone who can reach them. Everything else requires the panel password; the Palworld admin password never leaves the server.

## Development

```bash
bun install
bun run dev:api   # Go backend on :3001, reads .env
bun run dev       # Next.js dev server on :3000, proxies /api/* to :3001
bun run check     # typecheck, static export, Go tests, binary build
```

## License

MIT. See [LICENSE](./LICENSE).

This is an unofficial community project, not affiliated with or endorsed by Pocketpair. Palworld, its icon, and the map artwork under `public/palworld-map/` are the property of Pocketpair, Inc. and are not covered by the MIT license.

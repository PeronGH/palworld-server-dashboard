FROM oven/bun:1-slim AS frontend

ENV NEXT_TELEMETRY_DISABLED=1
WORKDIR /app

COPY package.json bun.lock ./
COPY scripts/patch-nextra-theme-docs.mjs ./scripts/patch-nextra-theme-docs.mjs
RUN bun install --frozen-lockfile

COPY . .
RUN bun run build && rm -rf out/readme

FROM golang:1-bookworm AS backend

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY main.go ./
COPY internal ./internal
COPY --from=frontend /app/out ./out

RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /palworld-server-dashboard .

FROM debian:bookworm-slim AS runner

ENV PORT=3000
ENV HOSTNAME=0.0.0.0
ENV DEMO_MODE=0

WORKDIR /app

# /app/data holds the panel credential store, FPS history ring, and player activity.
RUN apt-get update \
  && apt-get install -y --no-install-recommends ca-certificates \
  && rm -rf /var/lib/apt/lists/* \
  && groupadd --system --gid 1001 dashboard \
  && useradd --system --uid 1001 --gid dashboard dashboard \
  && mkdir -p /app/data \
  && chown dashboard:dashboard /app/data

COPY --from=backend /palworld-server-dashboard /app/palworld-server-dashboard

USER dashboard

EXPOSE 3000

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/app/palworld-server-dashboard", "--healthcheck"]

CMD ["/app/palworld-server-dashboard"]

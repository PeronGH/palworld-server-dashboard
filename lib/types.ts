export interface ServerConfig {
  serverIp: string
  restApiPort: string
  gamePort: string
  adminPassword: string
}

export interface Player {
  name: string
  accountName: string
  playerId: string
  userId: string
  ip: string
  ping: number
  location_x: number
  location_y: number
  level: number
}

// One guild base (a Palbox). Only present when the game server runs with
// -enable-gamedata-api.
export interface Base {
  guildName: string
  hue: number // 0-359, stable per guild
  location_x: number
  location_y: number
}

export interface ServerInfo {
  version: string
  servername: string
  description: string
  worldguid: string
}

export interface ServerMetrics {
  serverfps: number
  currentplayernum: number
  maxplayernum: number
  serverframetime: number
  uptime: number
  days: number
  basecampnum: number
}

// Sanitized payload served by the unauthenticated /api/public-view route and
// consumed by the /view page. Shared so the two sides cannot drift apart —
// only the fields named here ever go public (no worldguid, IPs, or IDs).
export interface PublicPlayer {
  name: string
  level: number
  ping: number
  hue: number // 0-359, the player's guild colour
  location_x: number
  location_y: number
}

// A known player who is not online right now.
export interface PublicOfflinePlayer {
  name: string
  lastSeen: number
}

export interface PublicSnapshot {
  info: Pick<ServerInfo, 'servername' | 'description' | 'version'>
  metrics: ServerMetrics
  players: PublicPlayer[]
  offline: PublicOfflinePlayer[]
  bases: Base[]
  generatedAt: number
}

export interface FpsSample {
  timestamp: number
  fps: number
}

export interface PlayerActivityEvent {
  timestamp: number
  type: 'join' | 'leave'
  name: string
  userId?: string
}

export interface PlayerActivityPayload {
  available: boolean
  events: PlayerActivityEvent[]
  updatedAt: number | null
}

export interface ConsoleLog {
  id: string
  type: 'success' | 'error' | 'info'
  message: string
  timestamp: Date
  endpoint: string
  rawResponse?: string
}

export interface BannedPlayer {
  name: string
  steamId: string
  bannedAt: string
}

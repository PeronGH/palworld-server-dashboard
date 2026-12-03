'use client'

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { LayersIcon, MapIcon, RefreshCwIcon, TreePineIcon } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { buildPalworldProxyHeaders, buildPalworldProxyPath, getPlayerKey, normalizePlayersPayload } from '@/lib/palworld'
import { useServer } from '@/lib/server-context'
import type { Base, Player } from '@/lib/types'
import points from '@/lib/map-points.json'

// [maxX, maxY, minX, minY] — DT_WorldMapUIData landScapeRealPositionMax/Min tuple shape (pak v1.0).
// Each bounds tuple pairs ONLY with its matching pak-native image below.
type MapBounds = readonly [number, number, number, number]
const WORLD_LANDSCAPE: MapBounds = [349400, 724400, -1099400, -724400] // DT-exact: MainMap
const TREE_LANDSCAPE: MapBounds = [689148.5, -476400.0, 347351.5, -818197.0] // DT-exact: World Tree sub-map
const MAP_IMAGE_URL = '/palworld-map/full-map-native-8192.webp' // world
const MAP_IMAGE_FALLBACK_URL = '/palworld-map/full-map-z4.png' // Firefox-safe fallback
const MAP_IMAGE_TREE_URL = '/palworld-map/full-map-tree-8192.webp' // tree
// The map is MAP_BASIS logical pixels wide at scale 1. The 8192px images reach
// native resolution at scale 2; deeper zoom only upscales, but markers stay sharp.
const MAP_BASIS = 4096
const MAX_SCALE = 16
const POI_ICON_SIZE = 42
const REFRESH_INTERVAL_MS = 5000

interface View {
  scale: number
  tx: number
  ty: number
}

interface MapFraction {
  fx: number
  fy: number
}

interface PlayerPoint {
  player: Player
  frac: MapFraction
  hue: number | null
}

interface LabelBox {
  groupId: string
  x: number
  y: number
  width: number
  height: number
}

function clamp(value: number, min: number, max: number) {
  return Math.min(max, Math.max(min, value))
}

function getFanoutOffset(index: number, count: number) {
  if (count <= 1) {
    return { x: 0, y: 0 }
  }

  const radius = count <= 3 ? 22 : count <= 6 ? 30 : 38 // screen px: labels live in viewport space
  const angleOffset = count === 2 ? Math.PI / 2 : -Math.PI / 2
  const angle = angleOffset + (index / count) * Math.PI * 2

  return {
    x: Math.cos(angle) * radius,
    y: Math.sin(angle) * radius,
  }
}

function toMapPosition([worldX, worldY]: [number, number], bounds: MapBounds): [number, number] {
  const x = -256 + (256 * (worldX - bounds[2])) / (bounds[0] - bounds[2])
  const y = (256 * (worldY - bounds[3])) / (bounds[1] - bounds[3])

  return [x, y]
}

// The coordinates the game itself shows on its map: world units scaled by 459
// around a fixed origin, with the axes swapped.
function toInGameCoordinates([mapX, mapY]: [number, number], bounds: MapBounds): [string, string] {
  const worldX = ((mapX + 256) * (bounds[0] - bounds[2])) / 256 + bounds[2]
  const worldY = (mapY * (bounds[1] - bounds[3])) / 256 + bounds[3]

  return [Math.round((worldY - 158000) / 459).toString(), Math.round((worldX + 123888) / 459).toString()]
}

function toMapFraction(position: [number, number], bounds: MapBounds): MapFraction {
  const [mapX, mapY] = toMapPosition(position, bounds)
  return { fx: mapY / 256, fy: -mapX / 256 }
}

function fitScale(width: number, height: number) {
  return Math.min(width, height) / MAP_BASIS
}

// Keep the map covering the viewport: centred when smaller, edge-clamped when larger.
function clampView(view: View, width: number, height: number): View {
  const size = MAP_BASIS * view.scale
  return {
    scale: view.scale,
    tx: size <= width ? (width - size) / 2 : clamp(view.tx, width - size, 0),
    ty: size <= height ? (height - size) / 2 : clamp(view.ty, height - size, 0),
  }
}

// Players closer than a zoom-dependent threshold share one cluster, so their
// labels fan out instead of stacking. Fully zoomed in, nobody is grouped.
function groupPlayers(playerPoints: PlayerPoint[], scale: number, fit: number): PlayerPoint[][] {
  const zoom = Math.round(Math.max(0, (scale / fit - 1) / 0.9) * 2) / 2
  const threshold = zoom >= 6 ? 0 : (38 * (1 - zoom / 6)) / (fit * (1 + zoom * 0.9)) / MAP_BASIS
  const visited = new Set<number>()
  const groups: PlayerPoint[][] = []

  for (let i = 0; i < playerPoints.length; i += 1) {
    if (visited.has(i)) continue
    const queue = [i]
    const members: PlayerPoint[] = []
    visited.add(i)

    while (queue.length > 0) {
      const current = playerPoints[queue.shift()!]
      members.push(current)
      for (let j = 0; j < playerPoints.length; j += 1) {
        if (visited.has(j)) continue
        const candidate = playerPoints[j]
        if (threshold > 0 && Math.hypot(candidate.frac.fx - current.frac.fx, candidate.frac.fy - current.frac.fy) <= threshold) {
          visited.add(j)
          queue.push(j)
        }
      }
    }
    groups.push(members)
  }
  return groups
}

function loadImage(src: string, onLoad: (image: HTMLImageElement) => void, onError?: () => void) {
  const image = new Image()
  image.onload = () => onLoad(image)
  if (onError) image.onerror = onError
  image.src = src
  return () => {
    image.onload = null
    image.onerror = null
  }
}

type LiveMapView = 'dashboard' | 'map'

// External data source for the public read-only /view page: the parent owns the
// players and the refresh, so the map never builds panel-auth proxy requests.
export interface LiveMapSource {
  players: Player[]
  bases?: Base[]
  playerHues?: Record<string, number> // keyed like getPlayerKey
  statusLabel: string
  onRefresh: () => Promise<void>
  refreshIntervalMs?: number
}

interface LiveMapProps {
  activeTab?: LiveMapView
  onTabChange?: (tab: LiveMapView) => void
  source?: LiveMapSource
}

export function LiveMap({ activeTab = 'map', onTabChange, source }: LiveMapProps) {
  let server: ReturnType<typeof useServer> | null = null
  try {
    server = useServer()
  } catch {
    server = null
  }

  if (!server && !source) {
    throw new Error('LiveMap must be used within a ServerProvider unless `source` is provided')
  }

  const config = server?.config ?? null
  const connectionStatus = server?.connectionStatus ?? 'disconnected'
  const contextPlayers = server?.players ?? []
  const setPlayers = server?.setPlayers ?? ((_nextPlayers: Player[]) => {})
  const players = source?.players ?? contextPlayers
  const bases = source?.bases ?? server?.bases ?? []
  const playerHues = source?.playerHues ?? server?.playerHues
  const statusLabel = source?.statusLabel ?? connectionStatus
  const refreshIntervalMs = source?.refreshIntervalMs ?? REFRESH_INTERVAL_MS
  const canRefresh = !!source || !!config
  const [mousePosition, setMousePosition] = useState<[string, string]>(['0', '0'])
  // Layer toggles persist across reloads (owner order 2026-07-10)
  const readLayer = (key: string, fallback: boolean) => {
    if (typeof window === 'undefined') return fallback
    const v = localStorage.getItem(`mapLayer.${key}`)
    return v === null ? fallback : v === '1'
  }
  const persistLayer = (key: string, setter: (v: boolean) => void) => (v: boolean) => {
    setter(v)
    localStorage.setItem(`mapLayer.${key}`, v ? '1' : '0')
  }
  const [showPlayers, setShowPlayersRaw] = useState(() => readLayer('players', true))
  const [showBases, setShowBasesRaw] = useState(() => readLayer('bases', true))
  const [showBossTowers, setShowBossTowersRaw] = useState(() => readLayer('bossTowers', false))
  const [showFastTravels, setShowFastTravelsRaw] = useState(() => readLayer('fastTravels', false))
  const setShowPlayers = persistLayer('players', setShowPlayersRaw)
  const setShowBases = persistLayer('bases', setShowBasesRaw)
  const setShowBossTowers = persistLayer('bossTowers', setShowBossTowersRaw)
  const setShowFastTravels = persistLayer('fastTravels', setShowFastTravelsRaw)
  // Map canvas: main World (default) <-> World Tree sub-map. Persists like the layer toggles.
  const [mapMode, setMapMode] = useState<'world' | 'tree'>(() => {
    if (typeof window === 'undefined') return 'world'
    return localStorage.getItem('mapMode') === 'tree' ? 'tree' : 'world'
  })
  const activeBounds = mapMode === 'tree' ? TREE_LANDSCAPE : WORLD_LANDSCAPE
  const mapImageUrl = mapMode === 'tree' ? MAP_IMAGE_TREE_URL : MAP_IMAGE_URL
  const mapImageFallbackUrl = mapMode === 'world' ? MAP_IMAGE_FALLBACK_URL : null
  const [useMapImageFallback, setUseMapImageFallback] = useState(false)
  const mapImageSrc = useMapImageFallback && mapImageFallbackUrl ? mapImageFallbackUrl : mapImageUrl
  const [isRefreshing, setIsRefreshing] = useState(false)
  const [mapImageLoaded, setMapImageLoaded] = useState(false)
  const [mapImageError, setMapImageError] = useState(false)
  const [isDragging, setIsDragging] = useState(false)
  const [isPageVisible, setIsPageVisible] = useState(true)

  const viewportRef = useRef<HTMLDivElement | null>(null)
  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  // The view lives outside React: gestures redraw the canvas directly, and there
  // is exactly one copy of it, so nothing can drift or replay a stale position.
  const viewRef = useRef<View | null>(null)
  const sizeRef = useRef({ width: 0, height: 0 })
  const frameRef = useRef<number | null>(null)
  const pointersRef = useRef(new Map<number, { x: number; y: number }>())
  const hoveredGroupRef = useRef<string | null>(null)
  const labelBoxesRef = useRef<LabelBox[]>([])
  const mapImageRef = useRef<HTMLImageElement | null>(null)
  const fastTravelIconRef = useRef<HTMLImageElement | null>(null)
  const bossTowerIconRef = useRef<HTMLImageElement | null>(null)

  const playerPoints = useMemo<PlayerPoint[]>(
    () => players
      .filter((player) => player.location_x !== 0 || player.location_y !== 0)
      .map((player) => ({
        player,
        frac: toMapFraction([player.location_x, player.location_y], activeBounds),
        hue: playerHues?.[getPlayerKey(player)] ?? null,
      })),
    [players, playerHues, activeBounds]
  )
  const baseMarkers = useMemo(
    () => bases.map((base) => ({
      guildName: base.guildName,
      hue: base.hue,
      frac: toMapFraction([base.location_x, base.location_y], activeBounds),
    })),
    [bases, activeBounds]
  )
  const fastTravelMarkers = useMemo(
    () => points.fast_travel.map((point) => toMapFraction([point[0], point[1]], activeBounds)),
    [activeBounds]
  )
  const bossTowerMarkers = useMemo(
    () => points.boss_tower.map((point) => toMapFraction([point[0], point[1]], activeBounds)),
    [activeBounds]
  )

  // Everything the painter needs. draw() reads it through a ref, so it never
  // closes over stale props and never has to be recreated.
  const scene = useMemo(() => ({
    playerPoints,
    baseMarkers,
    fastTravelMarkers,
    bossTowerMarkers,
    showPlayers,
    showBases,
    showFastTravels: showFastTravels && mapMode === 'world',
    showBossTowers: showBossTowers && mapMode === 'world',
  }), [playerPoints, baseMarkers, fastTravelMarkers, bossTowerMarkers, showPlayers, showBases, showFastTravels, showBossTowers, mapMode])
  const sceneRef = useRef(scene)

  const draw = useCallback(() => {
    const canvas = canvasRef.current
    const ctx = canvas?.getContext('2d')
    const view = viewRef.current
    const { width, height } = sizeRef.current
    if (!canvas || !ctx || !view || width === 0 || height === 0) return

    const dpr = window.devicePixelRatio || 1
    if (canvas.width !== Math.round(width * dpr) || canvas.height !== Math.round(height * dpr)) {
      canvas.width = Math.round(width * dpr)
      canvas.height = Math.round(height * dpr)
    }
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    ctx.clearRect(0, 0, width, height)

    const size = MAP_BASIS * view.scale
    const toScreen = (frac: MapFraction) => ({ x: view.tx + frac.fx * size, y: view.ty + frac.fy * size })
    const onScreen = (p: { x: number; y: number }, margin: number) =>
      p.x > -margin && p.x < width + margin && p.y > -margin && p.y < height + margin

    // Map: copy only the visible part of the image, so zoom depth is not limited
    // by how large a layer the browser can composite.
    const image = mapImageRef.current
    if (image) {
      const fx0 = clamp(-view.tx / size, 0, 1)
      const fy0 = clamp(-view.ty / size, 0, 1)
      const fx1 = clamp((width - view.tx) / size, 0, 1)
      const fy1 = clamp((height - view.ty) / size, 0, 1)
      ctx.imageSmoothingEnabled = true
      ctx.imageSmoothingQuality = 'high'
      ctx.drawImage(
        image,
        fx0 * image.naturalWidth, fy0 * image.naturalHeight,
        (fx1 - fx0) * image.naturalWidth, (fy1 - fy0) * image.naturalHeight,
        view.tx + fx0 * size, view.ty + fy0 * size,
        (fx1 - fx0) * size, (fy1 - fy0) * size,
      )
    }

    const scene = sceneRef.current
    const style = getComputedStyle(canvas)
    const color = (name: string) => style.getPropertyValue(name).trim()
    const primary = color('--primary')
    const card = color('--card')
    const foreground = color('--foreground')
    const border = color('--border')
    const fontFamily = style.fontFamily

    const drawIcons = (icon: HTMLImageElement | null, markers: MapFraction[]) => {
      if (!icon) return
      for (const frac of markers) {
        const p = toScreen(frac)
        if (onScreen(p, POI_ICON_SIZE)) {
          ctx.drawImage(icon, p.x - POI_ICON_SIZE / 2, p.y - POI_ICON_SIZE / 2, POI_ICON_SIZE, POI_ICON_SIZE)
        }
      }
    }
    if (scene.showFastTravels) drawIcons(fastTravelIconRef.current, scene.fastTravelMarkers)
    if (scene.showBossTowers) drawIcons(bossTowerIconRef.current, scene.bossTowerMarkers)

    const drawLabel = (text: string, centerX: number, top: number, font: string, paddingX: number, paddingY: number, textHeight: number, fill: string, fillAlpha: number, stroke: string, strokeAlpha: number) => {
      ctx.font = font
      const boxWidth = Math.ceil(ctx.measureText(text).width) + paddingX * 2
      const boxHeight = textHeight + paddingY * 2
      const x = Math.round(centerX - boxWidth / 2)
      const y = Math.round(top)
      ctx.globalAlpha = fillAlpha
      ctx.fillStyle = fill
      ctx.fillRect(x, y, boxWidth, boxHeight)
      ctx.globalAlpha = strokeAlpha
      ctx.strokeStyle = stroke
      ctx.lineWidth = 1
      ctx.strokeRect(x + 0.5, y + 0.5, boxWidth - 1, boxHeight - 1)
      ctx.globalAlpha = 1
      ctx.fillStyle = foreground
      ctx.textAlign = 'center'
      ctx.textBaseline = 'middle'
      ctx.fillText(text, x + boxWidth / 2, y + boxHeight / 2 + 1)
      return { x, y, width: boxWidth, height: boxHeight }
    }

    if (scene.showBases) {
      for (const base of scene.baseMarkers) {
        const p = toScreen(base.frac)
        if (!onScreen(p, 80)) continue
        ctx.shadowColor = 'rgba(0, 0, 0, 0.6)'
        ctx.shadowBlur = 5
        ctx.shadowOffsetY = 2
        ctx.beginPath()
        ctx.arc(p.x, p.y, 12, 0, Math.PI * 2)
        ctx.fillStyle = `hsl(${base.hue} 85% 60%)`
        ctx.fill()
        ctx.shadowColor = 'transparent'
        ctx.shadowBlur = 0
        ctx.shadowOffsetY = 0
        ctx.lineWidth = 1.5
        ctx.strokeStyle = `hsl(${base.hue} 70% 14% / 0.7)`
        ctx.stroke()
        // House glyph: roof, then body.
        ctx.fillStyle = `hsl(${base.hue} 70% 14%)`
        ctx.beginPath()
        ctx.moveTo(p.x, p.y - 7)
        ctx.lineTo(p.x + 7, p.y - 0.5)
        ctx.lineTo(p.x - 7, p.y - 0.5)
        ctx.closePath()
        ctx.fill()
        ctx.fillRect(p.x - 4.5, p.y - 0.5, 9, 6)
        drawLabel(base.guildName, p.x, p.y + 16, `500 11px ${fontFamily}`, 6, 2, 14, card, 0.85, `hsl(${base.hue} 85% 70%)`, 0.45)
      }
    }

    const labelBoxes: LabelBox[] = []
    if (scene.showPlayers) {
      const groups = groupPlayers(scene.playerPoints, view.scale, fitScale(width, height))
      // The hovered cluster is painted last so its labels sit on top.
      const ordered = groups
        .map((members) => ({ id: members.map((member) => getPlayerKey(member.player)).join('|'), members }))
        .sort((a, b) => Number(a.id === hoveredGroupRef.current) - Number(b.id === hoveredGroupRef.current))
      for (const group of ordered) {
        const hovered = group.id === hoveredGroupRef.current
        const cluster = group.members.length > 1
        group.members.forEach((member, index) => {
          const p = toScreen(member.frac)
          if (!onScreen(p, 160)) return
          const playerColor = member.hue === null ? primary : `hsl(${member.hue} 85% 58%)`
          ctx.globalAlpha = 0.28
          ctx.fillStyle = playerColor
          ctx.beginPath()
          ctx.arc(p.x, p.y, 12, 0, Math.PI * 2)
          ctx.fill()
          ctx.globalAlpha = 1
          ctx.beginPath()
          ctx.arc(p.x, p.y, 6, 0, Math.PI * 2)
          ctx.fill()
          ctx.lineWidth = 2
          ctx.strokeStyle = '#ffffff'
          ctx.stroke()

          const offset = getFanoutOffset(index, group.members.length)
          const box = drawLabel(
            member.player.name, p.x + offset.x, p.y + offset.y - 12 - 30,
            `600 15px ${fontFamily}`, 12, 5, 20,
            card, hovered ? 0.97 : 0.92,
            cluster && !hovered ? border : playerColor, cluster && !hovered ? 0.9 : 0.6,
          )
          labelBoxes.push({ groupId: group.id, ...box })
          labelBoxes.push({ groupId: group.id, x: p.x - 12, y: p.y - 12, width: 24, height: 24 })
        })
      }
    }
    labelBoxesRef.current = labelBoxes
  }, [])

  const requestDraw = useCallback(() => {
    if (frameRef.current != null) return
    frameRef.current = requestAnimationFrame(() => {
      frameRef.current = null
      draw()
    })
  }, [draw])

  const setView = useCallback((next: View) => {
    const { width, height } = sizeRef.current
    const scale = clamp(next.scale, fitScale(width, height), MAX_SCALE)
    viewRef.current = clampView({ ...next, scale }, width, height)
    requestDraw()
  }, [requestDraw])

  // Scale by `factor` while keeping the map point under (x, y) where it is.
  const zoomAt = useCallback((x: number, y: number, factor: number, moveX = 0, moveY = 0) => {
    const view = viewRef.current
    if (!view) return
    const { width, height } = sizeRef.current
    const scale = clamp(view.scale * factor, fitScale(width, height), MAX_SCALE)
    const k = scale / view.scale
    setView({ scale, tx: x + moveX - (x - view.tx) * k, ty: y + moveY - (y - view.ty) * k })
  }, [setView])

  // Repaint whenever anything the scene shows changes.
  useEffect(() => {
    sceneRef.current = scene
    requestDraw()
  }, [scene, requestDraw])

  useEffect(() => () => {
    if (frameRef.current != null) cancelAnimationFrame(frameRef.current)
    // Clear the handle too: a cancelled frame left in place would block every later draw.
    frameRef.current = null
  }, [])

  // Track the viewport size: fit on first measure, then keep the view valid on resize.
  useEffect(() => {
    const element = viewportRef.current
    if (!element) return

    const updateSize = () => {
      const width = element.clientWidth
      const height = element.clientHeight
      if (width === 0 || height === 0) return
      sizeRef.current = { width, height }
      const fit = fitScale(width, height)
      setView(viewRef.current ?? { scale: fit, tx: 0, ty: 0 })
    }

    updateSize()
    const observer = new ResizeObserver(updateSize)
    observer.observe(element)
    return () => observer.disconnect()
  }, [setView])

  // Map image: load off-DOM, fall back to the PNG once if the WebP cannot be decoded.
  useEffect(() => {
    mapImageRef.current = null
    setMapImageLoaded(false)
    setMapImageError(false)
    requestDraw()
    return loadImage(
      mapImageSrc,
      (image) => {
        mapImageRef.current = image
        setMapImageLoaded(true)
        requestDraw()
      },
      () => {
        if (mapImageFallbackUrl && mapImageSrc !== mapImageFallbackUrl) {
          setUseMapImageFallback(true)
          return
        }
        setMapImageError(true)
      },
    )
  }, [mapImageSrc, mapImageFallbackUrl, requestDraw])

  useEffect(() => {
    const stopFastTravel = loadImage('/palworld-map/fast_travel.webp', (image) => {
      fastTravelIconRef.current = image
      requestDraw()
    })
    const stopBossTower = loadImage('/palworld-map/boss_tower.webp', (image) => {
      bossTowerIconRef.current = image
      requestDraw()
    })
    return () => {
      stopFastTravel()
      stopBossTower()
    }
  }, [requestDraw])

  const switchMapMode = useCallback((mode: 'world' | 'tree') => {
    if (mode === mapMode) return
    setUseMapImageFallback(false)
    setMapMode(mode)
    localStorage.setItem('mapMode', mode)
    const { width, height } = sizeRef.current
    setView({ scale: fitScale(width, height), tx: 0, ty: 0 })
  }, [mapMode, setView])

  const sourceRefresh = source?.onRefresh
  const refreshPlayers = useCallback(async () => {
    if (sourceRefresh) {
      await sourceRefresh()
      return
    }

    if (!config) {
      return
    }

    const response = await fetch(buildPalworldProxyPath('players'), {
      headers: {
        Accept: 'application/json',
        ...buildPalworldProxyHeaders(config),
      },
      cache: 'no-store',
    })

    if (!response.ok) {
      const text = await response.text()
      throw new Error(text || 'players failed')
    }

    const payload = await response.json()
    setPlayers(normalizePlayersPayload(payload))
  }, [sourceRefresh, config, setPlayers])

  const refreshMap = useCallback(async () => {
    setIsRefreshing(true)

    try {
      await refreshPlayers()
    } finally {
      setIsRefreshing(false)
    }
  }, [refreshPlayers])

  useEffect(() => {
    const updateVisibility = () => setIsPageVisible(!document.hidden)

    updateVisibility()
    document.addEventListener('visibilitychange', updateVisibility)

    return () => {
      document.removeEventListener('visibilitychange', updateVisibility)
    }
  }, [])

  useEffect(() => {
    if (!canRefresh || !isPageVisible) {
      return
    }

    void refreshMap()
    const interval = window.setInterval(() => void refreshMap(), refreshIntervalMs)
    return () => window.clearInterval(interval)
  }, [canRefresh, isPageVisible, refreshMap, refreshIntervalMs])

  const localPoint = (event: { clientX: number; clientY: number }) => {
    const rect = canvasRef.current?.getBoundingClientRect()
    return { x: event.clientX - (rect?.left ?? 0), y: event.clientY - (rect?.top ?? 0) }
  }

  const handlePointerDown = (event: React.PointerEvent<HTMLCanvasElement>) => {
    if (event.pointerType === 'mouse' && event.button !== 0) return
    // Capture keeps move/up events coming even outside the window, so a drag can
    // never be left "stuck" and yank the map on the next mouse movement.
    event.currentTarget.setPointerCapture(event.pointerId)
    pointersRef.current.set(event.pointerId, localPoint(event))
    setIsDragging(true)
  }

  const handlePointerMove = (event: React.PointerEvent<HTMLCanvasElement>) => {
    const point = localPoint(event)
    const view = viewRef.current
    const pointers = pointersRef.current
    const previous = pointers.get(event.pointerId)

    if (view && previous) {
      if (pointers.size === 1) {
        setView({ scale: view.scale, tx: view.tx + point.x - previous.x, ty: view.ty + point.y - previous.y })
      } else {
        // Pinch: the midpoint of the first two pointers anchors the zoom and carries the pan.
        const measure = () => {
          const [a, b] = [...pointers.values()]
          return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2, distance: Math.hypot(a.x - b.x, a.y - b.y) }
        }
        const before = measure()
        pointers.set(event.pointerId, point)
        const after = measure()
        if (before.distance > 0) {
          zoomAt(before.x, before.y, after.distance / before.distance, after.x - before.x, after.y - before.y)
        }
      }
      pointers.set(event.pointerId, point)
    }

    if (view && event.pointerType === 'mouse') {
      const size = MAP_BASIS * view.scale
      const fx = clamp((point.x - view.tx) / size, 0, 1)
      const fy = clamp((point.y - view.ty) / size, 0, 1)
      const next = toInGameCoordinates([-fy * 256, fx * 256], activeBounds)
      setMousePosition((cur) => (cur[0] === next[0] && cur[1] === next[1] ? cur : next))

      const hit = labelBoxesRef.current.find(
        (box) => point.x >= box.x && point.x <= box.x + box.width && point.y >= box.y && point.y <= box.y + box.height,
      )
      if ((hit?.groupId ?? null) !== hoveredGroupRef.current) {
        hoveredGroupRef.current = hit?.groupId ?? null
        requestDraw()
      }
    }
  }

  const handlePointerEnd = (event: React.PointerEvent<HTMLCanvasElement>) => {
    pointersRef.current.delete(event.pointerId)
    if (pointersRef.current.size === 0) setIsDragging(false)
  }

  // Wheel needs a non-passive listener to stop the page from scrolling.
  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return

    const handleWheel = (event: WheelEvent) => {
      event.preventDefault()
      const point = localPoint(event)
      // Lines (Firefox mouse wheels) and pixels (everything else) on one scale;
      // one wheel notch is about 1.25x, trackpads zoom smoothly.
      const delta = clamp(event.deltaMode === 1 ? event.deltaY * 32 : event.deltaY, -120, 120)
      zoomAt(point.x, point.y, Math.exp(-delta * 0.0022))
    }

    canvas.addEventListener('wheel', handleWheel, { passive: false })
    return () => canvas.removeEventListener('wheel', handleWheel)
  }, [zoomAt])

  return (
    <div className="flex h-full w-full grow flex-col bg-background text-foreground lg:min-h-0">
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 border-b border-border/60 bg-card/70 px-4 py-3 backdrop-blur">
        <div>
          <div className="flex items-center gap-2 text-lg font-semibold">
            <span>Live Map V4</span>
            <span className="relative inline-flex h-2.5 w-2.5">
              <span className="status-dot absolute inline-flex h-full w-full animate-ping rounded-full bg-red-500 opacity-75" />
              <span className="status-dot relative inline-flex h-2.5 w-2.5 rounded-full bg-red-500" />
            </span>
          </div>
          <p className="mt-1 text-sm text-muted-foreground">
            Canvas renderer with live players and guild bases.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {onTabChange && (
            <Tabs
              value={activeTab}
              onValueChange={(value) => onTabChange(value === 'map' ? 'map' : 'dashboard')}
            >
              <TabsList className="h-10 rounded-md border border-border/60 bg-muted/20">
                <TabsTrigger value="dashboard" className="px-3 font-mono text-[11px] uppercase tracking-[0.2em] data-[state=active]:border-primary/60 data-[state=active]:bg-primary/10 data-[state=active]:text-primary sm:px-4">
                  Dashboard
                </TabsTrigger>
                <TabsTrigger value="map" className="px-3 font-mono text-[11px] uppercase tracking-[0.2em] data-[state=active]:border-primary/60 data-[state=active]:bg-primary/10 data-[state=active]:text-primary sm:px-4">
                  Live Map
                </TabsTrigger>
              </TabsList>
            </Tabs>
          )}

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="outline"
                size="sm"
                className="h-10 gap-2 border-border/60 bg-muted/20 font-mono text-[11px] uppercase tracking-[0.2em]"
              >
                <LayersIcon className="h-3.5 w-3.5" />
                Layers
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="center" className="w-56">
              <DropdownMenuLabel>Map Layers</DropdownMenuLabel>
              <DropdownMenuCheckboxItem
                checked={showFastTravels}
                onCheckedChange={setShowFastTravels}
                onSelect={(event) => event.preventDefault()}
                disabled={mapMode === 'tree'}
              >
                Fast Travel
              </DropdownMenuCheckboxItem>
              <DropdownMenuCheckboxItem
                checked={showBossTowers}
                onCheckedChange={setShowBossTowers}
                onSelect={(event) => event.preventDefault()}
                disabled={mapMode === 'tree'}
              >
                Boss Towers
              </DropdownMenuCheckboxItem>
              <DropdownMenuCheckboxItem
                checked={showBases}
                onCheckedChange={setShowBases}
                onSelect={(event) => event.preventDefault()}
              >
                Bases
              </DropdownMenuCheckboxItem>
              <DropdownMenuCheckboxItem
                checked={showPlayers}
                onCheckedChange={setShowPlayers}
                onSelect={(event) => event.preventDefault()}
              >
                Players
              </DropdownMenuCheckboxItem>
            </DropdownMenuContent>
          </DropdownMenu>

          <Tabs value={mapMode} onValueChange={(value) => switchMapMode(value === 'tree' ? 'tree' : 'world')}>
            <TabsList className="h-10 rounded-md border border-border/60 bg-muted/20">
              <TabsTrigger value="world" className="gap-1.5 px-3 font-mono text-[11px] uppercase tracking-[0.2em] data-[state=active]:border-primary/60 data-[state=active]:bg-primary/10 data-[state=active]:text-primary sm:px-4">
                <MapIcon className="h-3.5 w-3.5" />
                World
              </TabsTrigger>
              <TabsTrigger value="tree" className="gap-1.5 px-3 font-mono text-[11px] uppercase tracking-[0.2em] data-[state=active]:border-primary/60 data-[state=active]:bg-primary/10 data-[state=active]:text-primary sm:px-4">
                <TreePineIcon className="h-3.5 w-3.5" />
                Tree
              </TabsTrigger>
            </TabsList>
          </Tabs>

          <div className="flex h-10 items-center gap-2 rounded-md border border-border/60 bg-muted/20 px-3">
            <span className="font-mono text-[10px] uppercase tracking-[0.2em] text-muted-foreground">Cursor</span>
            <span className="inline-block w-[13ch] text-right font-mono text-xs tabular-nums text-foreground">
              {mousePosition[0]}, {mousePosition[1]}
            </span>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="secondary" className="border border-border/60 bg-muted/40 text-foreground hover:bg-muted/50">
            {statusLabel}
          </Badge>
          <Badge variant="secondary" className="border border-border/60 bg-muted/40 text-foreground hover:bg-muted/50">
            Players: {players.length}
          </Badge>
          <Button
            size="icon"
            variant="outline"
            className="border-border/70 bg-background/40 text-foreground hover:bg-muted/60 hover:text-foreground"
            onClick={() => void refreshMap()}
            disabled={isRefreshing || !canRefresh}
          >
            <RefreshCwIcon className={`h-4 w-4 ${isRefreshing ? 'animate-spin' : ''}`} />
          </Button>
        </div>
      </div>

      <div
        ref={viewportRef}
        className="relative aspect-square max-h-[80dvh] w-full grow overflow-hidden bg-background/40 lg:aspect-auto lg:max-h-none lg:min-h-0 lg:flex-1"
        style={{ overscrollBehavior: 'contain' }}
      >
        <canvas
          ref={canvasRef}
          className={`absolute inset-0 h-full w-full select-none ${isDragging ? 'cursor-grabbing' : 'cursor-grab'}`}
          style={{ touchAction: 'none' }}
          role="img"
          aria-label={mapMode === 'tree' ? 'Palworld World Tree map' : 'Palworld world map'}
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={handlePointerEnd}
          onPointerCancel={handlePointerEnd}
          onLostPointerCapture={handlePointerEnd}
        />

        {!mapImageLoaded && !mapImageError && (
          <div className="absolute inset-0 z-40 flex items-center justify-center bg-background/65">
            <div className="rounded-full border border-border/70 bg-card/85 px-4 py-2 text-sm font-medium text-foreground shadow-xl backdrop-blur">
              Loading map image...
            </div>
          </div>
        )}

        {mapImageError && (
          <div className="absolute inset-0 z-40 flex items-center justify-center bg-background/75 p-6">
            <div className="max-w-md rounded-2xl border border-destructive/35 bg-card/90 p-5 text-center text-foreground shadow-2xl">
              <div className="text-lg font-semibold">Map image failed to load</div>
              <p className="mt-2 text-sm text-muted-foreground">
                The app could not load <code className="font-mono text-destructive">{mapImageSrc}</code>.
              </p>
            </div>
          </div>
        )}
      </div>
    </div>
  )
}

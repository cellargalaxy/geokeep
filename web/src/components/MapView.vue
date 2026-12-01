<script setup lang="ts">
import maplibregl from 'maplibre-gl'
import 'maplibre-gl/dist/maplibre-gl.css'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t } from '../i18n'
import type { Lang, LocalPrefs, MapType, PointItem, PointStats, Theme } from '../types'
import {
  DEFAULT_3D_PITCH,
  DEFAULT_VERTICAL_FOV,
  GROUND_DEFAULT_EYE_HEIGHT,
  GROUND_DEFAULT_PITCH,
  GROUND_DEFAULT_ZOOM,
  GROUND_HILLSHADE_LOD_CONFIG,
  GROUND_IMAGERY_LOD_CONFIG,
  GROUND_MAX_EYE_HEIGHT,
  GROUND_MAX_PITCH,
  GROUND_MAX_ZOOM,
  GROUND_MIN_EYE_HEIGHT,
  GROUND_MIN_PITCH,
  GROUND_MIN_ZOOM,
  GROUND_TERRAIN_LOD_CONFIG,
  GROUND_VECTOR_LOD_CONFIG,
  TERRAIN_DEM_MAX_ZOOM,
  TERRAIN_EXAGGERATION,
  type PendingAerialPitchTransition,
  clamp,
  computeGroundLookTarget,
  computeGroundNearFarZ,
  createGroundTileZoomCalculator,
  groundEyeAltitudeMeters,
  groundLookDistanceForZoom,
  normalizeBearing,
  resolveAerialPitch,
  resolvePlaybackFollowPitch,
  terrainToRealElevation,
  wrapBearing,
  zoomFactorToFov,
} from '../utils/groundCamera'
import { attachOutdoorLabels, attachSatelliteOverlay, buildMapStyle } from '../utils/mapStyles'
import { registerTileCacheProtocol, transformTileRequest } from '../utils/tileCache'

const props = defineProps<{
  lang: Lang
  theme: Theme
  mapType: MapType
  showPoints: boolean
  showAnomalies: boolean
  showSatOverlay: boolean
  points: PointItem[]
  segments: [number, number][][]
  stats: PointStats
  initialViewport?: LocalPrefs['viewport']
  fitTrigger: number
  loading: boolean
}>()

const emit = defineEmits<{
  (e: 'viewport-change', vp: NonNullable<LocalPrefs['viewport']>): void
}>()

const mapContainer = ref<HTMLDivElement | null>(null)
let map: maplibregl.Map | null = null
let styleLoaded = false
let pendingCameraTransition: 'to3d' | 'to2d' | null = null
let didInitialFit = false
let pendingFitAfterLoad = false
let lastHandledFitTrigger = props.fitTrigger

// 视角状态（与地图手势双向同步，2D 支持水平旋转，3D 支持俯视至 90° 与定点地面观景）
const cameraPitch = ref(
  props.mapType === 'satellite3d' ? Math.max(props.initialViewport?.pitch ?? DEFAULT_3D_PITCH, 0) : 0,
)
const cameraBearing = ref(normalizeBearing(props.initialViewport?.bearing ?? 0))

// 3D 定点地面观景状态
interface GroundViewState {
  lng: number
  lat: number
  terrainEle: number
}
const pickingGroundPoint = ref(false)
const groundView = ref<GroundViewState | null>(null)
const groundEyeHeight = ref(GROUND_DEFAULT_EYE_HEIGHT)
const groundZoom = ref(GROUND_DEFAULT_ZOOM)
let groundBearing = 0
let groundPitch = GROUND_DEFAULT_PITCH
let savedOrbitCamera: {
  center: [number, number]
  zoom: number
  pitch: number
  bearing: number
} | null = null
const activePointers = new Map<number, { x: number; y: number }>()
let lastPinchDist = 0

const groundRealElevation = computed(() =>
  groundView.value ? Math.round(terrainToRealElevation(groundView.value.terrainEle)) : 0,
)

// 回放状态
const panelOpen = ref(true)
const playing = ref(false)
const followCamera = ref(true)
const playbackSpeed = ref(1)
const speedOptions = [1, 2, 5, 10, 30, 60]
const playbackProgress = ref(0)
let rafId: number | null = null
let lastFrameMs = 0
let lastCameraEaseMs = 0
let pendingAerialPitch: PendingAerialPitchTransition | null = null

function isValidRenderCoord(pt: Pick<PointItem, 'latitude' | 'longitude'>): boolean {
  return (
    Number.isFinite(pt.latitude) &&
    Number.isFinite(pt.longitude) &&
    pt.latitude >= -90 &&
    pt.latitude <= 90 &&
    pt.longitude >= -180 &&
    pt.longitude <= 180
  )
}

const playbackPoints = computed<PointItem[]>(() => {
  const list = props.showAnomalies ? props.points : props.points.filter((pt) => !pt.anomaly)
  return list.filter(isValidRenderCoord)
})

const currentPoint = computed<PointItem | null>(() => {
  const list = playbackPoints.value
  if (list.length === 0) return null
  const idx = Math.min(list.length - 1, Math.max(0, Math.floor(playbackProgress.value)))
  return list[idx]
})

const currentCoord = computed<[number, number] | null>(() => {
  const list = playbackPoints.value
  if (list.length === 0) return null
  const idx = Math.min(list.length - 1, Math.max(0, Math.floor(playbackProgress.value)))
  const nextIdx = Math.min(list.length - 1, idx + 1)
  const a = list[idx]
  const b = list[nextIdx]
  if (idx === nextIdx || b.timestamp - a.timestamp > 1800) {
    return [a.longitude, a.latitude]
  }
  const frac = playbackProgress.value - idx
  return [
    a.longitude + (b.longitude - a.longitude) * frac,
    a.latitude + (b.latitude - a.latitude) * frac,
  ]
})

function buildTrackGeoJson(): GeoJSON.FeatureCollection {
  return {
    type: 'FeatureCollection',
    features: props.segments.map((coords) => ({
      type: 'Feature',
      properties: {},
      geometry: {
        type: 'LineString',
        coordinates: coords,
      },
    })),
  }
}

function buildPointsGeoJson(onlyAnomaly: boolean): GeoJSON.FeatureCollection {
  return {
    type: 'FeatureCollection',
    features: props.points
      .filter((pt) => pt.anomaly === onlyAnomaly && isValidRenderCoord(pt))
      .map((pt) => ({
        type: 'Feature',
        properties: {
          id: pt.id,
          timestamp: pt.timestamp,
          speed: pt.speed ?? null,
          altitude: pt.altitude ?? null,
        },
        geometry: {
          type: 'Point',
          coordinates: [pt.longitude, pt.latitude],
        },
      })),
  }
}

function buildPlaybackGeoJson(): GeoJSON.FeatureCollection {
  const coord = currentCoord.value
  if (!coord) {
    return { type: 'FeatureCollection', features: [] }
  }
  return {
    type: 'FeatureCollection',
    features: [
      {
        type: 'Feature',
        properties: {},
        geometry: {
          type: 'Point',
          coordinates: coord,
        },
      },
    ],
  }
}

function ensureOverlayLayers() {
  // style.load 触发时样式结构已就绪，不能用 map.isStyleLoaded() 拦截（瓦片仍在拉取时它会返回 false）
  if (!map || !styleLoaded) return

  const trackColor =
    (props.mapType === 'street' && props.theme === 'light') || props.mapType === 'topo'
      ? '#2563eb'
      : '#38bdf8'

  if (!map.getSource('geokeep-tracks')) {
    map.addSource('geokeep-tracks', {
      type: 'geojson',
      data: buildTrackGeoJson(),
    })
    map.addLayer({
      id: 'geokeep-tracks-casing',
      type: 'line',
      source: 'geokeep-tracks',
      layout: { 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': 'rgba(15, 23, 42, 0.45)',
        'line-width': 5.5,
      },
    })
    map.addLayer({
      id: 'geokeep-tracks-line',
      type: 'line',
      source: 'geokeep-tracks',
      layout: { 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': trackColor,
        'line-width': 3.2,
      },
    })
  } else {
    ;(map.getSource('geokeep-tracks') as maplibregl.GeoJSONSource).setData(buildTrackGeoJson())
    if (map.getLayer('geokeep-tracks-line')) {
      map.setPaintProperty('geokeep-tracks-line', 'line-color', trackColor)
    }
  }

  if (!map.getSource('geokeep-points')) {
    map.addSource('geokeep-points', {
      type: 'geojson',
      data: buildPointsGeoJson(false),
    })
    map.addLayer({
      id: 'geokeep-points-circle',
      type: 'circle',
      source: 'geokeep-points',
      layout: { visibility: props.showPoints ? 'visible' : 'none' },
      paint: {
        'circle-radius': 4,
        'circle-color': trackColor,
        'circle-stroke-color': '#ffffff',
        'circle-stroke-width': 1.5,
      },
    })
  } else {
    ;(map.getSource('geokeep-points') as maplibregl.GeoJSONSource).setData(buildPointsGeoJson(false))
    if (map.getLayer('geokeep-points-circle')) {
      map.setLayoutProperty('geokeep-points-circle', 'visibility', props.showPoints ? 'visible' : 'none')
    }
  }

  if (!map.getSource('geokeep-anomalies')) {
    map.addSource('geokeep-anomalies', {
      type: 'geojson',
      data: buildPointsGeoJson(true),
    })
    map.addLayer({
      id: 'geokeep-anomalies-circle',
      type: 'circle',
      source: 'geokeep-anomalies',
      layout: { visibility: props.showAnomalies ? 'visible' : 'none' },
      paint: {
        'circle-radius': 4.5,
        'circle-color': '#ef4444',
        'circle-stroke-color': '#ffffff',
        'circle-stroke-width': 1.5,
      },
    })
  } else {
    ;(map.getSource('geokeep-anomalies') as maplibregl.GeoJSONSource).setData(buildPointsGeoJson(true))
    if (map.getLayer('geokeep-anomalies-circle')) {
      map.setLayoutProperty(
        'geokeep-anomalies-circle',
        'visibility',
        props.showAnomalies ? 'visible' : 'none',
      )
    }
  }

  if (!map.getSource('geokeep-playback')) {
    map.addSource('geokeep-playback', {
      type: 'geojson',
      data: buildPlaybackGeoJson(),
    })
    map.addLayer({
      id: 'geokeep-playback-halo',
      type: 'circle',
      source: 'geokeep-playback',
      paint: {
        'circle-radius': 11,
        'circle-color': 'rgba(245, 158, 11, 0.35)',
      },
    })
    map.addLayer({
      id: 'geokeep-playback-dot',
      type: 'circle',
      source: 'geokeep-playback',
      paint: {
        'circle-radius': 6,
        'circle-color': '#f59e0b',
        'circle-stroke-color': '#ffffff',
        'circle-stroke-width': 2.2,
      },
    })
  } else {
    ;(map.getSource('geokeep-playback') as maplibregl.GeoJSONSource).setData(buildPlaybackGeoJson())
  }

  if (groundView.value) {
    setGroundTileLod(true)
  }
}

function updatePlaybackMarker(forceFollow = false, targetPitch?: number) {
  if (!map || !styleLoaded) return
  const src = map.getSource('geokeep-playback') as maplibregl.GeoJSONSource | undefined
  if (src) {
    src.setData(buildPlaybackGeoJson())
  }
  const coord = currentCoord.value
  if (coord && followCamera.value && (playing.value || forceFollow)) {
    const now = performance.now()
    let effectivePitch = targetPitch
    if (effectivePitch !== undefined) {
      pendingAerialPitch = { pitch: effectivePitch, untilMs: now + 380 }
    } else if (pendingAerialPitch) {
      const decision = resolvePlaybackFollowPitch(
        pendingAerialPitch,
        map.getPitch(),
        now,
        forceFollow,
      )
      pendingAerialPitch = decision.nextPending
      if (decision.skipEase) {
        return
      }
      if (decision.pitch !== undefined) {
        effectivePitch = decision.pitch
      }
    }
    if (forceFollow || now - lastCameraEaseMs > 90) {
      lastCameraEaseMs = now
      const easeOpts: maplibregl.EaseToOptions = {
        center: coord,
        duration: forceFollow ? 350 : 120,
      }
      if (effectivePitch !== undefined) {
        easeOpts.pitch = effectivePitch
        cameraPitch.value = Math.round(effectivePitch)
      }
      map.easeTo(easeOpts)
    }
  }
}

function fitToData() {
  if (!map || !styleLoaded || props.points.length === 0) return
  pendingAerialPitch = null
  const wasGroundView = groundView.value !== null
  const prevOrbitPitch = savedOrbitCamera?.pitch
  if (wasGroundView || pickingGroundPoint.value) {
    exitGroundView(false)
  }
  const renderable = props.points.filter(isValidRenderCoord)
  if (renderable.length === 0) return
  const list = props.showAnomalies ? renderable : renderable.filter((pt) => !pt.anomaly)
  const target = list.length > 0 ? list : renderable
  let minLng = Infinity
  let maxLng = -Infinity
  let minLat = Infinity
  let maxLat = -Infinity
  for (const pt of target) {
    if (pt.longitude < minLng) minLng = pt.longitude
    if (pt.longitude > maxLng) maxLng = pt.longitude
    if (pt.latitude < minLat) minLat = pt.latitude
    if (pt.latitude > maxLat) maxLat = pt.latitude
  }
  if (!Number.isFinite(minLng)) return
  const targetPitch =
    props.mapType === 'satellite3d'
      ? resolveAerialPitch(map.getPitch(), prevOrbitPitch, wasGroundView)
      : 0
  cameraPitch.value = Math.round(targetPitch)
  if (minLng === maxLng && minLat === maxLat) {
    map.flyTo({
      center: [minLng, minLat],
      zoom: 14,
      pitch: targetPitch,
      bearing: map.getBearing(),
    })
    return
  }
  map.fitBounds(
    [
      [minLng, minLat],
      [maxLng, maxLat],
    ],
    {
      padding: { top: 60, left: 50, right: 50, bottom: panelOpen.value ? 150 : 70 },
      maxZoom: 16,
      pitch: targetPitch,
      bearing: map.getBearing(),
      duration: 600,
    },
  )
}

function setMapDefaultInteractions(enabled: boolean) {
  if (!map) return
  const handlers = [
    map.dragPan,
    map.scrollZoom,
    map.boxZoom,
    map.dragRotate,
    map.doubleClickZoom,
    map.touchZoomRotate,
    map.touchPitch,
    map.keyboard,
  ]
  for (const handler of handlers) {
    if (!handler) continue
    if (enabled) handler.enable()
    else handler.disable()
  }
}

const groundTerrainLod = createGroundTileZoomCalculator(
  GROUND_TERRAIN_LOD_CONFIG.lodBias,
  GROUND_TERRAIN_LOD_CONFIG.maxZoomCap,
)
const groundHillshadeLod = createGroundTileZoomCalculator(
  GROUND_HILLSHADE_LOD_CONFIG.lodBias,
  GROUND_HILLSHADE_LOD_CONFIG.maxZoomCap,
)
const groundImageryLod = createGroundTileZoomCalculator(
  GROUND_IMAGERY_LOD_CONFIG.lodBias,
  GROUND_IMAGERY_LOD_CONFIG.maxZoomCap,
)
const groundVectorLod = createGroundTileZoomCalculator(
  GROUND_VECTOR_LOD_CONFIG.lodBias,
  GROUND_VECTOR_LOD_CONFIG.maxZoomCap,
)

function setGroundTileLod(enabled: boolean) {
  if (!map || !styleLoaded) return
  const pairs: [string, ReturnType<typeof createGroundTileZoomCalculator>][] = [
    ['terrainDem', groundTerrainLod],
    ['hillshadeDem', groundHillshadeLod],
    ['basemap', groundImageryLod],
    ['openmaptiles', groundVectorLod],
    ['geokeep-tracks', groundVectorLod],
    ['geokeep-points', groundVectorLod],
    ['geokeep-anomalies', groundVectorLod],
    ['geokeep-playback', groundVectorLod],
  ]
  for (const [id, fn] of pairs) {
    const source = map.getSource(id)
    if (source) {
      source.calculateTileZoom = enabled ? fn : undefined
    }
  }
}

function queryHighestTerrainElevation(lng: number, lat: number): number | null {
  if (!map) return null
  if (map.terrain) {
    // 直接按 DEM 最高层级采样（MapLibre 自动回退到当前已加载的最精细瓦片），
    // 避免 90° 平视时 queryTerrainElevation 内部默认覆盖瓦片计算退化到 0 级导致海拔采样失真
    return map.terrain.getElevationForLngLatZoom(
      new maplibregl.LngLat(lng, lat),
      TERRAIN_DEM_MAX_ZOOM,
    )
  }
  return map.queryTerrainElevation([lng, lat])
}

function applyGroundCamera() {
  if (!map || !styleLoaded || !groundView.value) return
  const { lng, lat, terrainEle } = groundView.value
  const eyeAlt = groundEyeAltitudeMeters(terrainEle, groundEyeHeight.value)
  const fov = zoomFactorToFov(groundZoom.value)
  const lookDistance = groundLookDistanceForZoom(groundZoom.value)
  // 关闭中心点自动贴地钳制，防止 MapLibre 每帧把前视目标点海拔覆盖到相机海拔导致旋转时海拔剧变或掉入山体
  map.setCenterClampedToGround(false)
  // 先调整光学视场角再计算机位参数，防止 cameraToCenterDistance 变化将机位拉离地面穿入山体
  map.setVerticalFieldOfView(fov)
  const { target, targetAltitudeMeters } = computeGroundLookTarget(
    { lng, lat },
    eyeAlt,
    groundBearing,
    groundPitch,
    lookDistance,
  )
  const opts = map.calculateCameraOptionsFromTo(
    new maplibregl.LngLat(lng, lat),
    eyeAlt,
    new maplibregl.LngLat(target.lng, target.lat),
    targetAltitudeMeters,
  )
  opts.elevation = targetAltitudeMeters
  opts.pitch = groundPitch
  opts.bearing = groundBearing
  map.jumpTo(opts)
  // 固定近裁剪面为 3 米，并按当前海拔与海平面视线距动态抬高远裁剪面，防止高海拔或缩放时雾效透视矩阵近远翻转导致山体发白
  const { nearZ, farZ } = computeGroundNearFarZ(
    map.transform.cameraToCenterDistance,
    lookDistance,
    groundPitch,
    targetAltitudeMeters,
  )
  map.transform.overrideNearFarZ(nearZ, farZ)
  map.triggerRepaint()
  cameraBearing.value = normalizeBearing(groundBearing)
  cameraPitch.value = Math.round(groundPitch)
}

function refreshGroundElevation() {
  if (!map || !styleLoaded || !groundView.value || props.mapType !== 'satellite3d') return
  const latestEle = queryHighestTerrainElevation(groundView.value.lng, groundView.value.lat)
  if (
    latestEle === null ||
    !Number.isFinite(latestEle) ||
    (latestEle === 0 && Math.abs(groundView.value.terrainEle) > 20)
  ) {
    return
  }
  if (Math.abs(latestEle - groundView.value.terrainEle) > 0.5) {
    groundView.value = { ...groundView.value, terrainEle: latestEle }
    applyGroundCamera()
  }
}

function startPickGroundPoint() {
  if (!map || !styleLoaded || props.mapType !== 'satellite3d') return
  stopPlayback()
  pickingGroundPoint.value = true
}

function cancelPickGroundPoint() {
  pickingGroundPoint.value = false
}

function enterGroundView(lng: number, lat: number) {
  if (!map || !styleLoaded || props.mapType !== 'satellite3d') return
  if (!Number.isFinite(lng) || !Number.isFinite(lat) || Math.abs(lat) > 85) return
  stopPlayback()
  if (!groundView.value) {
    const center = map.getCenter()
    savedOrbitCamera = {
      center: [center.lng, center.lat],
      zoom: map.getZoom(),
      pitch: map.getPitch(),
      bearing: map.getBearing(),
    }
  }
  const terrainEle = queryHighestTerrainElevation(lng, lat) ?? 0
  groundBearing = wrapBearing(map.getBearing())
  groundPitch = GROUND_DEFAULT_PITCH
  groundZoom.value = GROUND_DEFAULT_ZOOM
  groundEyeHeight.value = GROUND_DEFAULT_EYE_HEIGHT
  pickingGroundPoint.value = false
  groundView.value = { lng, lat, terrainEle }
  activePointers.clear()
  lastPinchDist = 0
  setMapDefaultInteractions(false)
  map.setCenterClampedToGround(false)
  setGroundTileLod(true)
  applyGroundCamera()
}

function exitGroundView(restoreCamera = true) {
  activePointers.clear()
  lastPinchDist = 0
  pickingGroundPoint.value = false
  const wasActive = groundView.value !== null
  groundView.value = null
  if (!map) {
    savedOrbitCamera = null
    return
  }
  if (wasActive) {
    setMapDefaultInteractions(true)
    setGroundTileLod(false)
    map.transform.clearNearFarZOverride()
    map.setCenterClampedToGround(true)
    map.setVerticalFieldOfView(DEFAULT_VERTICAL_FOV)
    if (restoreCamera && savedOrbitCamera) {
      map.jumpTo(savedOrbitCamera)
      cameraPitch.value = Math.round(savedOrbitCamera.pitch)
      cameraBearing.value = normalizeBearing(savedOrbitCamera.bearing)
    }
  }
  savedOrbitCamera = null
}

function repickGroundPoint() {
  exitGroundView(true)
  pickingGroundPoint.value = true
}

function onGroundPointerDown(event: PointerEvent) {
  if (!groundView.value || !mapContainer.value) return
  if (event.pointerType === 'mouse' && event.button !== 0) return
  if ((event.target as HTMLElement | null)?.closest('.maplibregl-ctrl')) return
  activePointers.set(event.pointerId, { x: event.clientX, y: event.clientY })
  try {
    mapContainer.value.setPointerCapture(event.pointerId)
  } catch {
    // 忽略不支持指针捕获的设备
  }
  if (activePointers.size === 2) {
    const pts = Array.from(activePointers.values())
    lastPinchDist = Math.hypot(pts[0].x - pts[1].x, pts[0].y - pts[1].y)
  }
}

function onGroundPointerMove(event: PointerEvent) {
  if (!groundView.value || !mapContainer.value || !activePointers.has(event.pointerId)) return
  const prev = activePointers.get(event.pointerId)!
  const dx = event.clientX - prev.x
  const dy = event.clientY - prev.y
  activePointers.set(event.pointerId, { x: event.clientX, y: event.clientY })

  if (activePointers.size === 1) {
    const height = Math.max(200, mapContainer.value.clientHeight)
    const fov = zoomFactorToFov(groundZoom.value)
    const degPerPx = fov / height
    groundBearing = wrapBearing(groundBearing - dx * degPerPx * 1.15)
    groundPitch = clamp(groundPitch + dy * degPerPx * 0.9, GROUND_MIN_PITCH, GROUND_MAX_PITCH)
    applyGroundCamera()
  } else if (activePointers.size === 2) {
    const pts = Array.from(activePointers.values())
    const dist = Math.hypot(pts[0].x - pts[1].x, pts[0].y - pts[1].y)
    if (lastPinchDist > 10 && dist > 10) {
      groundZoom.value = clamp(
        groundZoom.value * (dist / lastPinchDist),
        GROUND_MIN_ZOOM,
        GROUND_MAX_ZOOM,
      )
      applyGroundCamera()
    }
    lastPinchDist = dist
  }
}

function onGroundPointerUp(event: PointerEvent) {
  activePointers.delete(event.pointerId)
  if (activePointers.size < 2) {
    lastPinchDist = 0
  }
}

function onGroundWheel(event: WheelEvent) {
  if (!groundView.value) return
  event.preventDefault()
  const scale = event.deltaY < 0 ? 1.12 : 1 / 1.12
  groundZoom.value = clamp(groundZoom.value * scale, GROUND_MIN_ZOOM, GROUND_MAX_ZOOM)
  applyGroundCamera()
}

function onKeyDown(event: KeyboardEvent) {
  if (event.key !== 'Escape') return
  if (groundView.value) {
    exitGroundView(true)
  } else if (pickingGroundPoint.value) {
    cancelPickGroundPoint()
  }
}

function onPitchInput(event: Event) {
  pendingAerialPitch = null
  const val = Number((event.target as HTMLInputElement).value)
  if (groundView.value) {
    groundPitch = clamp(val, GROUND_MIN_PITCH, GROUND_MAX_PITCH)
    applyGroundCamera()
    return
  }
  cameraPitch.value = val
  if (map && styleLoaded) {
    map.setPitch(val)
  }
}

function onBearingInput(event: Event) {
  const val = Number((event.target as HTMLInputElement).value)
  if (groundView.value) {
    groundBearing = wrapBearing(val)
    applyGroundCamera()
    return
  }
  cameraBearing.value = val
  if (map && styleLoaded) {
    map.setBearing(val)
  }
}

function onGroundZoomInput(event: Event) {
  const val = Number((event.target as HTMLInputElement).value)
  groundZoom.value = clamp(val, GROUND_MIN_ZOOM, GROUND_MAX_ZOOM)
  applyGroundCamera()
}

function onGroundEyeHeightInput(event: Event) {
  const val = Number((event.target as HTMLInputElement).value)
  groundEyeHeight.value = clamp(val, GROUND_MIN_EYE_HEIGHT, GROUND_MAX_EYE_HEIGHT)
  applyGroundCamera()
}

function rotateBearing(delta: number) {
  if (!map || !styleLoaded) return
  if (groundView.value) {
    groundBearing = wrapBearing(groundBearing + delta)
    applyGroundCamera()
    return
  }
  const next = normalizeBearing(map.getBearing() + delta)
  cameraBearing.value = next
  map.easeTo({ bearing: next, duration: 250 })
}

function resetCamera() {
  if (!map || !styleLoaded) return
  pendingAerialPitch = null
  if (groundView.value) {
    groundBearing = 0
    groundPitch = GROUND_DEFAULT_PITCH
    groundZoom.value = GROUND_DEFAULT_ZOOM
    groundEyeHeight.value = GROUND_DEFAULT_EYE_HEIGHT
    applyGroundCamera()
    return
  }
  cameraBearing.value = 0
  if (props.mapType === 'satellite3d') {
    cameraPitch.value = DEFAULT_3D_PITCH
    map.easeTo({ pitch: DEFAULT_3D_PITCH, bearing: 0, duration: 350 })
  } else {
    map.easeTo({ bearing: 0, duration: 300 })
  }
}

function stopPlayback() {
  playing.value = false
  pendingAerialPitch = null
  if (rafId !== null) {
    cancelAnimationFrame(rafId)
    rafId = null
  }
}

function togglePlay() {
  if (playbackPoints.value.length < 2) return
  if (playing.value) {
    stopPlayback()
    return
  }
  const wasGroundView = groundView.value !== null
  const prevOrbitPitch = savedOrbitCamera?.pitch
  if (wasGroundView || pickingGroundPoint.value) {
    exitGroundView(false)
  }
  if (playbackProgress.value >= playbackPoints.value.length - 1) {
    playbackProgress.value = 0
  }
  playing.value = true
  const now = performance.now()
  lastFrameMs = now
  if (props.mapType === 'satellite3d' && map) {
    if (wasGroundView || map.getPitch() < 20 || map.getPitch() >= 80) {
      const targetPitch = resolveAerialPitch(map.getPitch(), prevOrbitPitch, wasGroundView)
      cameraPitch.value = Math.round(targetPitch)
      const easeOpts: maplibregl.EaseToOptions = { pitch: targetPitch, duration: 500 }
      if (followCamera.value && currentCoord.value) {
        easeOpts.center = currentCoord.value
      }
      pendingAerialPitch = { pitch: targetPitch, untilMs: now + 520 }
      lastCameraEaseMs = now
      map.easeTo(easeOpts)
    }
  }
  rafId = requestAnimationFrame(stepPlayback)
}

function stepPlayback(now: number) {
  if (!playing.value) return
  const dtSec = Math.min(0.25, (now - lastFrameMs) / 1000)
  lastFrameMs = now

  const maxIdx = playbackPoints.value.length - 1
  if (maxIdx <= 0) {
    stopPlayback()
    return
  }
  const nextProgress = playbackProgress.value + dtSec * 3 * playbackSpeed.value
  if (nextProgress >= maxIdx) {
    playbackProgress.value = maxIdx
    updatePlaybackMarker(true)
    stopPlayback()
    return
  }
  playbackProgress.value = nextProgress
  updatePlaybackMarker(false)
  rafId = requestAnimationFrame(stepPlayback)
}

function onScrub(event: Event) {
  let restorePitch: number | undefined
  if (groundView.value && followCamera.value) {
    const prevOrbitPitch = savedOrbitCamera?.pitch
    exitGroundView(false)
    if (props.mapType === 'satellite3d' && map) {
      restorePitch = resolveAerialPitch(map.getPitch(), prevOrbitPitch, true)
    }
  }
  const value = Number((event.target as HTMLInputElement).value)
  playbackProgress.value = value
  updatePlaybackMarker(true, restorePitch)
}

function formatTime(ts: number | undefined): string {
  if (!ts) return '—'
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

function formatDistance(meters: number): string {
  return `${(meters / 1000).toFixed(2)} km`
}

function formatDuration(sec: number): string {
  if (!sec || sec <= 0) return `0${t(props.lang, 'secShort')}`
  const h = Math.floor(sec / 3600)
  const m = Math.floor((sec % 3600) / 60)
  const s = Math.floor(sec % 60)
  const parts: string[] = []
  if (h > 0) parts.push(`${h}${t(props.lang, 'hourShort')}`)
  if (m > 0 || h > 0) parts.push(`${m}${t(props.lang, 'minShort')}`)
  parts.push(`${s}${t(props.lang, 'secShort')}`)
  return parts.join(' ')
}

let cleanupGroundListeners: (() => void) | null = null

onMounted(() => {
  const container = mapContainer.value
  if (!container) return
  if (props.fitTrigger !== lastHandledFitTrigger) {
    lastHandledFitTrigger = props.fitTrigger
    pendingFitAfterLoad = true
  }
  registerTileCacheProtocol(maplibregl)
  const vp = props.initialViewport
  const initPitch =
    props.mapType === 'satellite3d'
      ? vp?.pitch && vp.pitch > 0
        ? vp.pitch
        : DEFAULT_3D_PITCH
      : 0
  const initBearing = vp?.bearing ?? 0
  cameraPitch.value = Math.round(initPitch)
  cameraBearing.value = normalizeBearing(initBearing)

  map = new maplibregl.Map({
    container,
    style: buildMapStyle(props.mapType, props.theme),
    transformRequest: transformTileRequest,
    center: vp ? [vp.lng, vp.lat] : [116.4, 39.9],
    zoom: vp ? vp.zoom : 4,
    pitch: initPitch,
    bearing: initBearing,
    maxPitch: 90,
    dragRotate: true,
    pitchWithRotate: true,
    touchPitch: true,
  })
  map.addControl(new maplibregl.NavigationControl({ visualizePitch: true }), 'top-right')
  map.addControl(new maplibregl.ScaleControl({ maxWidth: 120, unit: 'metric' }), 'bottom-left')

  container.addEventListener('pointerdown', onGroundPointerDown)
  container.addEventListener('pointermove', onGroundPointerMove)
  container.addEventListener('pointerup', onGroundPointerUp)
  container.addEventListener('pointercancel', onGroundPointerUp)
  container.addEventListener('wheel', onGroundWheel, { passive: false })
  window.addEventListener('keydown', onKeyDown)
  cleanupGroundListeners = () => {
    container.removeEventListener('pointerdown', onGroundPointerDown)
    container.removeEventListener('pointermove', onGroundPointerMove)
    container.removeEventListener('pointerup', onGroundPointerUp)
    container.removeEventListener('pointercancel', onGroundPointerUp)
    container.removeEventListener('wheel', onGroundWheel)
    window.removeEventListener('keydown', onKeyDown)
  }

  map.on('style.load', () => {
    if (!map) return
    styleLoaded = true
    if (props.mapType === 'street') {
      attachOutdoorLabels(map, props.lang, props.theme === 'dark')
    } else if (props.mapType === 'satellite2d' || props.mapType === 'satellite3d') {
      attachSatelliteOverlay(map, props.lang, props.showSatOverlay)
    }
    if (props.mapType === 'satellite3d' && map.getSource('terrainDem')) {
      map.setTerrain({ source: 'terrainDem', exaggeration: TERRAIN_EXAGGERATION })
    } else if (map.getTerrain()) {
      map.setTerrain(null)
    }
    ensureOverlayLayers()

    if (pendingCameraTransition === 'to3d') {
      pendingCameraTransition = null
      cameraPitch.value = DEFAULT_3D_PITCH
      map.easeTo({ pitch: DEFAULT_3D_PITCH, duration: 500 })
    } else if (pendingCameraTransition === 'to2d') {
      pendingCameraTransition = null
      cameraPitch.value = 0
      map.easeTo({ pitch: 0, duration: 400 })
    } else if (pendingFitAfterLoad && props.points.length > 0) {
      pendingFitAfterLoad = false
      didInitialFit = true
      fitToData()
    } else if (!didInitialFit && !vp && props.points.length > 0) {
      didInitialFit = true
      fitToData()
    }
  })

  map.on('click', (e) => {
    if (pickingGroundPoint.value && props.mapType === 'satellite3d' && styleLoaded) {
      enterGroundView(e.lngLat.lng, e.lngLat.lat)
    }
  })

  map.on('sourcedata', (e) => {
    if (groundView.value && e.sourceId === 'terrainDem' && (e.isSourceLoaded || Boolean(e.tile))) {
      refreshGroundElevation()
    }
  })

  map.on('idle', () => {
    if (groundView.value) {
      refreshGroundElevation()
    }
  })

  map.on('resize', () => {
    if (groundView.value) {
      applyGroundCamera()
    }
  })

  map.on('pitch', () => {
    if (map && !groundView.value) {
      cameraPitch.value = Math.round(map.getPitch())
    }
  })

  map.on('rotate', () => {
    if (map && !groundView.value) {
      cameraBearing.value = normalizeBearing(map.getBearing())
    }
  })

  map.on('moveend', () => {
    if (!map || groundView.value) return
    const center = map.getCenter()
    emit('viewport-change', {
      lng: Number(center.lng.toFixed(5)),
      lat: Number(center.lat.toFixed(5)),
      zoom: Number(map.getZoom().toFixed(2)),
      pitch: Number(map.getPitch().toFixed(1)),
      bearing: Number(map.getBearing().toFixed(1)),
    })
  })
})

onBeforeUnmount(() => {
  stopPlayback()
  exitGroundView(false)
  if (cleanupGroundListeners) {
    cleanupGroundListeners()
    cleanupGroundListeners = null
  }
  if (map) {
    map.remove()
    map = null
  }
})

watch(
  [() => props.mapType, () => props.theme],
  ([newMapType, newTheme], [oldMapType, oldTheme]) => {
    if (!map) return
    // 非街区地图不受页面浅色深色切换影响，避免无意义的底图重载
    if (newMapType === oldMapType && newMapType !== 'street' && newTheme !== oldTheme) {
      return
    }
    stopPlayback()
    const groundAnchor = groundView.value
      ? {
          center: [groundView.value.lng, groundView.value.lat] as [number, number],
          zoom: savedOrbitCamera?.zoom ?? Math.min(map.getZoom(), 14),
        }
      : null
    if (groundAnchor || pickingGroundPoint.value) {
      exitGroundView(false)
    }
    // 切换样式前必须先停掉镜头动画并卸载 3D 地形，否则样式过渡期间触发地形深度绘制会导致渲染队列死锁黑屏
    map.stop()
    if (map.getTerrain()) {
      map.setTerrain(null)
    }
    if (groundAnchor && newMapType !== 'satellite3d') {
      cameraPitch.value = 0
      map.jumpTo({
        center: groundAnchor.center,
        zoom: groundAnchor.zoom,
        pitch: 0,
        bearing: map.getBearing(),
      })
    }
    styleLoaded = false
    if (newMapType === 'satellite3d' && oldMapType !== 'satellite3d') {
      pendingCameraTransition = 'to3d'
    } else if (newMapType !== 'satellite3d' && oldMapType === 'satellite3d') {
      pendingCameraTransition = 'to2d'
    } else {
      pendingCameraTransition = null
    }
    map.setStyle(buildMapStyle(newMapType, newTheme), { diff: false })
  },
)

watch(
  [() => props.lang, () => props.showSatOverlay],
  ([newLang, newSatOverlay]) => {
    if (!map || !styleLoaded) return
    if (props.mapType === 'street') {
      attachOutdoorLabels(map, newLang, props.theme === 'dark')
    } else if (props.mapType === 'satellite2d' || props.mapType === 'satellite3d') {
      attachSatelliteOverlay(map, newLang, newSatOverlay)
    }
  },
)

// 仅切换静态位置点图层显隐时不中断当前回放进度
watch(
  () => props.showPoints,
  () => {
    if (map && styleLoaded) {
      ensureOverlayLayers()
    }
  },
)

watch(
  [() => props.points, () => props.segments, () => props.showAnomalies],
  () => {
    stopPlayback()
    playbackProgress.value = 0
    if (map && styleLoaded) {
      ensureOverlayLayers()
    }
  },
)

watch(
  () => props.fitTrigger,
  (next) => {
    if (next === lastHandledFitTrigger) return
    lastHandledFitTrigger = next
    if (map && styleLoaded && props.points.length > 0) {
      pendingFitAfterLoad = false
      didInitialFit = true
      fitToData()
    } else {
      pendingFitAfterLoad = true
    }
  },
)

watch(
  () => props.points,
  (next) => {
    if (next.length === 0 || !map || !styleLoaded) return
    if (pendingFitAfterLoad) {
      pendingFitAfterLoad = false
      didInitialFit = true
      fitToData()
    } else if (!didInitialFit && !props.initialViewport) {
      didInitialFit = true
      fitToData()
    }
  },
)
</script>

<template>
  <div class="map-shell">
    <div
      ref="mapContainer"
      class="map-canvas"
      :class="{
        'map-picking': pickingGroundPoint,
        'map-ground-view': groundView !== null,
      }"
    ></div>

    <div class="map-floating-actions">
      <button v-if="points.length > 0" class="btn btn-secondary btn-sm shadow-sm" @click="fitToData">
        {{ t(lang, 'fitTrack') }}
      </button>
      <span v-if="loading" class="badge badge-running shadow-sm">{{ t(lang, 'loading') }}</span>
    </div>

    <div class="camera-3d-panel shadow-sm">
      <div v-if="groundView" class="ground-view-meta mono">
        <span>{{ groundView.lat.toFixed(4) }}, {{ groundView.lng.toFixed(4) }}</span>
        <span>{{ t(lang, 'groundElevation') }} {{ groundRealElevation }}m</span>
      </div>

      <div v-if="mapType === 'satellite3d'" class="camera-3d-row">
        <span class="camera-3d-label">{{ t(lang, 'cameraPitch') }}</span>
        <input
          type="range"
          :min="groundView ? GROUND_MIN_PITCH : 0"
          :max="GROUND_MAX_PITCH"
          step="1"
          :value="cameraPitch"
          class="camera-3d-slider"
          @input="onPitchInput"
        />
        <span class="mono camera-3d-val">{{ cameraPitch }}°</span>
      </div>

      <div class="camera-3d-row">
        <span class="camera-3d-label">{{ t(lang, 'cameraBearing') }}</span>
        <input
          type="range"
          min="-180"
          max="180"
          step="1"
          :value="cameraBearing"
          class="camera-3d-slider"
          @input="onBearingInput"
        />
        <span class="mono camera-3d-val">{{ cameraBearing }}°</span>
      </div>

      <div v-if="groundView" class="camera-3d-row">
        <span class="camera-3d-label">{{ t(lang, 'groundZoom') }}</span>
        <input
          type="range"
          :min="GROUND_MIN_ZOOM"
          :max="GROUND_MAX_ZOOM"
          step="0.1"
          :value="groundZoom"
          class="camera-3d-slider"
          @input="onGroundZoomInput"
        />
        <span class="mono camera-3d-val">{{ groundZoom.toFixed(1) }}x</span>
      </div>

      <div v-if="groundView" class="camera-3d-row">
        <span class="camera-3d-label">{{ t(lang, 'groundEyeHeight') }}</span>
        <input
          type="range"
          :min="GROUND_MIN_EYE_HEIGHT"
          :max="GROUND_MAX_EYE_HEIGHT"
          step="1"
          :value="groundEyeHeight"
          class="camera-3d-slider"
          @input="onGroundEyeHeightInput"
        />
        <span class="mono camera-3d-val">{{ groundEyeHeight }}m</span>
      </div>

      <div class="camera-3d-actions">
        <button class="btn btn-secondary btn-sm" @click="rotateBearing(-45)">↺ -45°</button>
        <button class="btn btn-secondary btn-sm" @click="rotateBearing(45)">↻ +45°</button>
        <button class="btn btn-ghost btn-sm" @click="resetCamera">{{ t(lang, 'cameraReset') }}</button>
      </div>

      <template v-if="mapType === 'satellite3d'">
        <div class="camera-divider"></div>
        <div v-if="pickingGroundPoint" class="ground-view-hint">
          {{ t(lang, 'groundViewPickHint') }}
        </div>
        <div class="camera-3d-actions">
          <button
            v-if="!groundView && !pickingGroundPoint"
            class="btn btn-primary btn-sm btn-block"
            @click="startPickGroundPoint"
          >
            {{ t(lang, 'groundView') }}
          </button>
          <button
            v-else-if="pickingGroundPoint"
            class="btn btn-secondary btn-sm btn-block"
            @click="cancelPickGroundPoint"
          >
            {{ t(lang, 'groundViewCancel') }}
          </button>
          <template v-else>
            <button class="btn btn-secondary btn-sm" style="flex: 1" @click="repickGroundPoint">
              {{ t(lang, 'groundViewRepick') }}
            </button>
            <button class="btn btn-danger btn-sm" style="flex: 1" @click="exitGroundView(true)">
              {{ t(lang, 'groundViewExit') }}
            </button>
          </template>
        </div>
      </template>
    </div>

    <div class="playback-panel" :class="{ collapsed: !panelOpen }">
      <div class="playback-header" @click="panelOpen = !panelOpen">
        <div class="playback-title-group">
          <strong>{{ t(lang, 'playbackTitle') }}</strong>
          <span class="mono small">{{ formatTime(currentPoint?.timestamp) }}</span>
          <span v-if="stats.simplified" class="badge badge-pending">{{ t(lang, 'simplifiedHint') }}</span>
        </div>
        <div class="playback-stats">
          <span>{{ t(lang, 'statsPoints') }}: <b>{{ stats.point_count }}</b></span>
          <span>{{ t(lang, 'statsDistance') }}: <b>{{ formatDistance(stats.distance_meters) }}</b></span>
          <span>{{ t(lang, 'statsDuration') }}: <b>{{ formatDuration(stats.duration_seconds) }}</b></span>
          <button class="btn btn-ghost btn-sm" @click.stop="panelOpen = !panelOpen">
            {{ panelOpen ? '▾' : '▴' }}
          </button>
        </div>
      </div>

      <div v-if="panelOpen" class="playback-body">
        <div class="playback-controls">
          <button
            class="btn btn-primary btn-sm"
            :disabled="playbackPoints.length < 2"
            @click="togglePlay"
          >
            {{ playing ? t(lang, 'pause') : t(lang, 'play') }}
          </button>

          <select v-model.number="playbackSpeed" class="select select-sm">
            <option v-for="spd in speedOptions" :key="spd" :value="spd">{{ spd }}x</option>
          </select>

          <label class="toggle-chip">
            <input v-model="followCamera" type="checkbox" />
            <span>{{ t(lang, 'followCamera') }}</span>
          </label>

          <input
            type="range"
            class="playback-slider"
            min="0"
            :max="Math.max(0, playbackPoints.length - 1)"
            step="0.1"
            :value="playbackProgress"
            :disabled="playbackPoints.length < 2"
            @input="onScrub"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import maplibregl from 'maplibre-gl'
import 'maplibre-gl/dist/maplibre-gl.css'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t } from '../i18n'
import type { Lang, LocalPrefs, MapType, PointItem, PointStats, Theme } from '../types'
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

// 3D 视角状态（与地图手势双向同步）
const cameraPitch = ref(props.mapType === 'satellite3d' ? Math.max(props.initialViewport?.pitch ?? 58, 0) : 0)
const cameraBearing = ref(normalizeBearing(props.initialViewport?.bearing ?? 0))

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

function normalizeBearing(deg: number): number {
  let val = ((deg + 180) % 360 + 360) % 360 - 180
  if (val === -180) val = 180
  return Math.round(val)
}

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
}

function updatePlaybackMarker(forceFollow = false) {
  if (!map || !styleLoaded) return
  const src = map.getSource('geokeep-playback') as maplibregl.GeoJSONSource | undefined
  if (src) {
    src.setData(buildPlaybackGeoJson())
  }
  const coord = currentCoord.value
  if (coord && followCamera.value && (playing.value || forceFollow)) {
    const now = performance.now()
    if (forceFollow || now - lastCameraEaseMs > 90) {
      lastCameraEaseMs = now
      map.easeTo({
        center: coord,
        duration: forceFollow ? 350 : 120,
      })
    }
  }
}

function fitToData() {
  if (!map || !styleLoaded || props.points.length === 0) return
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
  const targetPitch = props.mapType === 'satellite3d' ? (map.getPitch() > 0 ? map.getPitch() : 58) : 0
  if (minLng === maxLng && minLat === maxLat) {
    map.flyTo({
      center: [minLng, minLat],
      zoom: 14,
      pitch: targetPitch,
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
      bearing: props.mapType === 'satellite3d' ? map.getBearing() : 0,
      duration: 600,
    },
  )
}

function onPitchInput(event: Event) {
  const val = Number((event.target as HTMLInputElement).value)
  cameraPitch.value = val
  if (map && styleLoaded) {
    map.setPitch(val)
  }
}

function onBearingInput(event: Event) {
  const val = Number((event.target as HTMLInputElement).value)
  cameraBearing.value = val
  if (map && styleLoaded) {
    map.setBearing(val)
  }
}

function rotateBearing(delta: number) {
  if (!map || !styleLoaded) return
  const next = normalizeBearing(map.getBearing() + delta)
  cameraBearing.value = next
  map.easeTo({ bearing: next, duration: 250 })
}

function reset3dCamera() {
  if (!map || !styleLoaded) return
  cameraPitch.value = 58
  cameraBearing.value = 0
  map.easeTo({ pitch: 58, bearing: 0, duration: 350 })
}

function stopPlayback() {
  playing.value = false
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
  if (playbackProgress.value >= playbackPoints.value.length - 1) {
    playbackProgress.value = 0
  }
  playing.value = true
  lastFrameMs = performance.now()
  if (props.mapType === 'satellite3d' && map && map.getPitch() < 20) {
    map.easeTo({ pitch: 58, duration: 500 })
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
  const value = Number((event.target as HTMLInputElement).value)
  playbackProgress.value = value
  updatePlaybackMarker(true)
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

onMounted(() => {
  if (!mapContainer.value) return
  if (props.fitTrigger !== lastHandledFitTrigger) {
    lastHandledFitTrigger = props.fitTrigger
    pendingFitAfterLoad = true
  }
  registerTileCacheProtocol(maplibregl)
  const vp = props.initialViewport
  const initPitch = props.mapType === 'satellite3d' ? Math.max(vp?.pitch ?? 58, 45) : 0
  const initBearing = props.mapType === 'satellite3d' ? (vp?.bearing ?? 0) : 0
  cameraPitch.value = Math.round(initPitch)
  cameraBearing.value = normalizeBearing(initBearing)

  map = new maplibregl.Map({
    container: mapContainer.value,
    style: buildMapStyle(props.mapType, props.theme),
    transformRequest: transformTileRequest,
    center: vp ? [vp.lng, vp.lat] : [116.4, 39.9],
    zoom: vp ? vp.zoom : 4,
    pitch: initPitch,
    bearing: initBearing,
    maxPitch: 85,
    dragRotate: true,
    pitchWithRotate: true,
    touchPitch: true,
  })
  map.addControl(new maplibregl.NavigationControl({ visualizePitch: true }), 'top-right')
  map.addControl(new maplibregl.ScaleControl({ maxWidth: 120, unit: 'metric' }), 'bottom-left')

  map.on('style.load', () => {
    if (!map) return
    styleLoaded = true
    if (props.mapType === 'street') {
      attachOutdoorLabels(map, props.lang, props.theme === 'dark')
    } else if (props.mapType === 'satellite2d') {
      attachSatelliteOverlay(map, props.lang, props.showSatOverlay)
    }
    if (props.mapType === 'satellite3d' && map.getSource('terrainDem')) {
      map.setTerrain({ source: 'terrainDem', exaggeration: 1.3 })
    } else if (map.getTerrain()) {
      map.setTerrain(null)
    }
    ensureOverlayLayers()

    if (pendingCameraTransition === 'to3d') {
      pendingCameraTransition = null
      cameraPitch.value = 58
      map.easeTo({ pitch: 58, duration: 500 })
    } else if (pendingCameraTransition === 'to2d') {
      pendingCameraTransition = null
      cameraPitch.value = 0
      cameraBearing.value = 0
      map.easeTo({ pitch: 0, bearing: 0, duration: 400 })
    } else if (pendingFitAfterLoad && props.points.length > 0) {
      pendingFitAfterLoad = false
      didInitialFit = true
      fitToData()
    } else if (!didInitialFit && !vp && props.points.length > 0) {
      didInitialFit = true
      fitToData()
    }
  })

  map.on('pitch', () => {
    if (map) {
      cameraPitch.value = Math.round(map.getPitch())
    }
  })

  map.on('rotate', () => {
    if (map) {
      cameraBearing.value = normalizeBearing(map.getBearing())
    }
  })

  map.on('moveend', () => {
    if (!map) return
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
    // 切换样式前必须先停掉镜头动画并卸载 3D 地形，否则样式过渡期间触发地形深度绘制会导致渲染队列死锁黑屏
    map.stop()
    if (map.getTerrain()) {
      map.setTerrain(null)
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
    } else if (props.mapType === 'satellite2d') {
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
    <div ref="mapContainer" class="map-canvas"></div>

    <div class="map-floating-actions">
      <button v-if="points.length > 0" class="btn btn-secondary btn-sm shadow-sm" @click="fitToData">
        {{ t(lang, 'fitTrack') }}
      </button>
      <span v-if="loading" class="badge badge-running shadow-sm">{{ t(lang, 'loading') }}</span>
    </div>

    <div v-if="mapType === 'satellite3d'" class="camera-3d-panel shadow-sm">
      <div class="camera-3d-row">
        <span class="camera-3d-label">{{ t(lang, 'cameraPitch') }}</span>
        <input
          type="range"
          min="0"
          max="80"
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
      <div class="camera-3d-actions">
        <button class="btn btn-secondary btn-sm" @click="rotateBearing(-45)">↺ -45°</button>
        <button class="btn btn-secondary btn-sm" @click="rotateBearing(45)">↻ +45°</button>
        <button class="btn btn-ghost btn-sm" @click="reset3dCamera">{{ t(lang, 'cameraReset') }}</button>
      </div>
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

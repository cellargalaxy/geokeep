import type maplibregl from 'maplibre-gl'
import type { ExpressionSpecification, StyleSpecification } from 'maplibre-gl'
import type { Lang, MapType, Theme } from '../types'

const OPENFREEMAP_LIGHT_STYLE = 'https://tiles.openfreemap.org/styles/liberty'
const OPENFREEMAP_DARK_STYLE = 'https://tiles.openfreemap.org/styles/dark'
const OPENFREEMAP_PLANET_URL = 'https://tiles.openfreemap.org/planet'
const OPENFREEMAP_GLYPHS_URL = 'https://tiles.openfreemap.org/fonts/{fontstack}/{range}.pbf'
// Mapterhorn 公开全球 Terrarium 高程瓦片（Cloudflare 全球边缘，512px webp，全球覆盖至 12 级）
const MAPTERHORN_DEM_TILES = ['https://tiles.mapterhorn.com/{z}/{x}/{y}.webp']

const SAT_OVERLAY_LAYER_IDS = [
  'sat-path-casing',
  'sat-path-line',
  'sat-track-casing',
  'sat-track-line',
  'sat-minor-casing',
  'sat-minor-line',
  'sat-major-casing',
  'sat-major-line',
  'sat-highway-casing',
  'sat-highway-line',
  'sat-rail-line',
  'sat-road-labels',
  'sat-place-labels',
  'geokeep-park-labels',
  'geokeep-mountain-peaks',
]

export function buildMapStyle(mapType: MapType, theme: Theme): StyleSpecification | string {
  if (mapType === 'street') {
    return theme === 'dark' ? OPENFREEMAP_DARK_STYLE : OPENFREEMAP_LIGHT_STYLE
  }

  if (mapType === 'topo') {
    return {
      version: 8,
      sources: {
        basemap: {
          type: 'raster',
          tiles: [
            'https://a.tile.opentopomap.org/{z}/{x}/{y}.png',
            'https://b.tile.opentopomap.org/{z}/{x}/{y}.png',
            'https://c.tile.opentopomap.org/{z}/{x}/{y}.png',
          ],
          tileSize: 256,
          // OpenTopoMap 高缩放层级部分区域返回 404，限制 15 级由客户端平滑超采样
          maxzoom: 15,
          attribution: '&copy; OpenStreetMap contributors, SRTM | OpenTopoMap',
        },
      },
      layers: [{ id: 'basemap-layer', type: 'raster', source: 'basemap' }],
    }
  }

  if (mapType === 'satellite2d') {
    return {
      version: 8,
      glyphs: OPENFREEMAP_GLYPHS_URL,
      sources: {
        basemap: {
          type: 'raster',
          tiles: [
            'https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}',
          ],
          tileSize: 256,
          maxzoom: 18,
          attribution: 'Tiles &copy; Esri',
        },
        openmaptiles: {
          type: 'vector',
          url: OPENFREEMAP_PLANET_URL,
          attribution: '&copy; OpenStreetMap contributors',
        },
      },
      layers: [{ id: 'basemap-layer', type: 'raster', source: 'basemap' }],
    }
  }

  // 三维卫星地图：terrainDem 与 hillshadeDem 拆分为独立源避免 MapLibre 内部 DEM 纹理争用，
  // 真实三维地形在 style.load 后由 map.setTerrain 挂载并在切离前先卸载，避免样式切换期崩溃
  return {
    version: 8,
    glyphs: OPENFREEMAP_GLYPHS_URL,
    sky: {
      'sky-color': '#78b7f0',
      'sky-horizon-blend': 0.5,
      'horizon-color': '#dbeafe',
      'horizon-fog-blend': 0.5,
      'fog-color': '#e2e8f0',
      'fog-ground-blend': 0.5,
    },
    sources: {
      basemap: {
        type: 'raster',
        tiles: [
          'https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}',
        ],
        tileSize: 256,
        maxzoom: 18,
        attribution: 'Tiles &copy; Esri',
      },
      openmaptiles: {
        type: 'vector',
        url: OPENFREEMAP_PLANET_URL,
        attribution: '&copy; OpenStreetMap contributors',
      },
      terrainDem: {
        type: 'raster-dem',
        tiles: MAPTERHORN_DEM_TILES,
        tileSize: 512,
        maxzoom: 12,
        encoding: 'terrarium',
        attribution: '&copy; Mapterhorn',
      },
      hillshadeDem: {
        type: 'raster-dem',
        tiles: MAPTERHORN_DEM_TILES,
        tileSize: 512,
        maxzoom: 12,
        encoding: 'terrarium',
      },
    },
    layers: [
      { id: 'basemap-layer', type: 'raster', source: 'basemap' },
      {
        id: 'terrain-hillshade',
        type: 'hillshade',
        source: 'hillshadeDem',
        paint: {
          'hillshade-exaggeration': 0.35,
          'hillshade-shadow-color': '#101828',
        },
      },
    ],
  }
}

function localizedNameExpr(lang: Lang): ExpressionSpecification {
  if (lang === 'zh') {
    return ['coalesce', ['get', 'name:zh-Hans'], ['get', 'name:zh'], ['get', 'name'], ['get', 'name_en']]
  }
  return ['coalesce', ['get', 'name_en'], ['get', 'name']]
}

// 补齐 OpenFreeMap 矢量底图默认未渲染的山峰（mountain_peak）与保护区/公园（park）地名标注
export function attachOutdoorLabels(map: maplibregl.Map, lang: Lang, isDark: boolean): void {
  if (!map.getSource('openmaptiles')) return

  const nameExpr = localizedNameExpr(lang)
  const peakTextField: ExpressionSpecification = isDark
    ? [
        'case',
        ['has', 'ele'],
        ['concat', '▲ ', nameExpr, '\n', ['number-format', ['get', 'ele'], {}], 'm'],
        ['concat', '▲ ', nameExpr],
      ]
    : [
        'case',
        ['has', 'ele'],
        ['concat', nameExpr, '\n', ['number-format', ['get', 'ele'], {}], 'm'],
        nameExpr,
      ]

  if (!map.getLayer('geokeep-park-labels')) {
    map.addLayer({
      id: 'geokeep-park-labels',
      type: 'symbol',
      source: 'openmaptiles',
      'source-layer': 'park',
      minzoom: 9,
      filter: ['any', ['has', 'name'], ['has', 'name:zh'], ['has', 'name_en']],
      layout: {
        'symbol-sort-key': ['coalesce', ['get', 'rank'], 99],
        'text-field': nameExpr,
        'text-font': ['Noto Sans Regular'],
        'text-size': ['interpolate', ['linear'], ['zoom'], 9, 10.5, 14, 13],
        'text-max-width': 8,
        'text-padding': 4,
      },
      paint: {
        'text-color': isDark ? '#86efac' : '#166534',
        'text-halo-color': isDark ? 'rgba(15, 23, 42, 0.85)' : 'rgba(255, 255, 255, 0.9)',
        'text-halo-width': 1.5,
      },
    })
  } else {
    map.setLayoutProperty('geokeep-park-labels', 'text-field', nameExpr)
  }

  if (!map.getLayer('geokeep-mountain-peaks')) {
    const layout: maplibregl.SymbolLayerSpecification['layout'] = {
      'symbol-sort-key': ['coalesce', ['get', 'rank'], 99],
      'text-field': peakTextField,
      'text-font': ['Noto Sans Bold'],
      'text-size': ['interpolate', ['linear'], ['zoom'], 9, 10.5, 13, 12],
      'text-max-width': 9,
      'text-padding': 3,
    }
    if (!isDark) {
      layout['icon-image'] = 'mountain'
      layout['icon-size'] = 0.9
      layout['text-anchor'] = 'top'
      layout['text-offset'] = [0, 0.65]
    }
    map.addLayer({
      id: 'geokeep-mountain-peaks',
      type: 'symbol',
      source: 'openmaptiles',
      'source-layer': 'mountain_peak',
      minzoom: 8,
      filter: ['any', ['has', 'name'], ['has', 'name:zh'], ['has', 'name_en']],
      layout,
      paint: {
        'text-color': isDark ? '#fde68a' : '#4a2c0a',
        'text-halo-color': isDark ? 'rgba(15, 23, 42, 0.9)' : 'rgba(255, 255, 255, 0.92)',
        'text-halo-width': 1.6,
      },
    })
  } else {
    map.setLayoutProperty('geokeep-mountain-peaks', 'text-field', peakTextField)
  }
}

// 为 2D / 3D 卫星地图叠加矢量道路、林道、徒步步道、路名、行政地名及山峰/保护区标注
export function attachSatelliteOverlay(
  map: maplibregl.Map,
  lang: Lang,
  visible: boolean,
): void {
  if (!map.getSource('openmaptiles')) return

  const vis = visible ? 'visible' : 'none'
  const nameExpr = localizedNameExpr(lang)

  if (!map.getLayer('sat-path-casing')) {
    // 徒步步道与山路（虚线亮琥珀色加暗边，贴近户外地形图风格）
    map.addLayer({
      id: 'sat-path-casing',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 12,
      filter: ['match', ['get', 'class'], ['path', 'pedestrian'], true, false],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': 'rgba(15, 23, 42, 0.72)',
        'line-width': ['interpolate', ['linear'], ['zoom'], 12, 2.4, 16, 4.2],
      },
    })
    map.addLayer({
      id: 'sat-path-line',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 12,
      filter: ['match', ['get', 'class'], ['path', 'pedestrian'], true, false],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'butt' },
      paint: {
        'line-color': '#fbbf24',
        'line-width': ['interpolate', ['linear'], ['zoom'], 12, 1.3, 16, 2.4],
        'line-dasharray': [3, 2],
      },
    })

    // 林道与乡间土路
    map.addLayer({
      id: 'sat-track-casing',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 12,
      filter: ['match', ['get', 'class'], ['track', 'service'], true, false],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': 'rgba(15, 23, 42, 0.68)',
        'line-width': ['interpolate', ['linear'], ['zoom'], 12, 2.6, 16, 4.6],
      },
    })
    map.addLayer({
      id: 'sat-track-line',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 12,
      filter: ['match', ['get', 'class'], ['track', 'service'], true, false],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'butt' },
      paint: {
        'line-color': 'rgba(254, 243, 199, 0.92)',
        'line-width': ['interpolate', ['linear'], ['zoom'], 12, 1.4, 16, 2.6],
        'line-dasharray': [5, 2],
      },
    })

    // 支路与县乡道路
    map.addLayer({
      id: 'sat-minor-casing',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 11,
      filter: ['match', ['get', 'class'], ['minor', 'tertiary'], true, false],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': 'rgba(15, 23, 42, 0.72)',
        'line-width': ['interpolate', ['linear'], ['zoom'], 11, 2.5, 16, 6],
      },
    })
    map.addLayer({
      id: 'sat-minor-line',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 11,
      filter: ['match', ['get', 'class'], ['minor', 'tertiary'], true, false],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': 'rgba(255, 255, 255, 0.9)',
        'line-width': ['interpolate', ['linear'], ['zoom'], 11, 1.3, 16, 3.8],
      },
    })

    // 国道、省道与主干道
    map.addLayer({
      id: 'sat-major-casing',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 8,
      filter: ['match', ['get', 'class'], ['secondary', 'primary', 'trunk'], true, false],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': 'rgba(15, 23, 42, 0.78)',
        'line-width': ['interpolate', ['linear'], ['zoom'], 8, 2.2, 15, 7.5],
      },
    })
    map.addLayer({
      id: 'sat-major-line',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 8,
      filter: ['match', ['get', 'class'], ['secondary', 'primary', 'trunk'], true, false],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': '#fde047',
        'line-width': ['interpolate', ['linear'], ['zoom'], 8, 1.2, 15, 4.8],
      },
    })

    // 高速公路
    map.addLayer({
      id: 'sat-highway-casing',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 5,
      filter: ['==', ['get', 'class'], 'motorway'],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': 'rgba(15, 23, 42, 0.82)',
        'line-width': ['interpolate', ['linear'], ['zoom'], 5, 2, 15, 8.5],
      },
    })
    map.addLayer({
      id: 'sat-highway-line',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 5,
      filter: ['==', ['get', 'class'], 'motorway'],
      layout: { visibility: vis, 'line-join': 'round', 'line-cap': 'round' },
      paint: {
        'line-color': '#fb923c',
        'line-width': ['interpolate', ['linear'], ['zoom'], 5, 1.1, 15, 5.5],
      },
    })

    // 铁路
    map.addLayer({
      id: 'sat-rail-line',
      type: 'line',
      source: 'openmaptiles',
      'source-layer': 'transportation',
      minzoom: 9,
      filter: ['==', ['get', 'class'], 'rail'],
      layout: { visibility: vis },
      paint: {
        'line-color': 'rgba(226, 232, 240, 0.82)',
        'line-width': 1.5,
        'line-dasharray': [4, 4],
      },
    })

    // 道路名称
    map.addLayer({
      id: 'sat-road-labels',
      type: 'symbol',
      source: 'openmaptiles',
      'source-layer': 'transportation_name',
      minzoom: 11,
      layout: {
        visibility: vis,
        'symbol-placement': 'line',
        'text-field': ['coalesce', nameExpr, ['get', 'ref']],
        'text-font': ['Noto Sans Regular'],
        'text-size': ['interpolate', ['linear'], ['zoom'], 11, 10, 15, 12],
        'text-max-angle': 30,
      },
      paint: {
        'text-color': '#f8fafc',
        'text-halo-color': 'rgba(15, 23, 42, 0.9)',
        'text-halo-width': 1.6,
      },
    })

    // 城镇与村落地名
    map.addLayer({
      id: 'sat-place-labels',
      type: 'symbol',
      source: 'openmaptiles',
      'source-layer': 'place',
      minzoom: 5,
      filter: ['match', ['get', 'class'], ['city', 'town', 'village', 'hamlet', 'suburb'], true, false],
      layout: {
        visibility: vis,
        'symbol-sort-key': ['coalesce', ['get', 'rank'], 99],
        'text-field': nameExpr,
        'text-font': ['Noto Sans Bold'],
        'text-size': [
          'match',
          ['get', 'class'],
          'city',
          14,
          'town',
          12.5,
          11,
        ],
        'text-max-width': 8,
      },
      paint: {
        'text-color': '#ffffff',
        'text-halo-color': 'rgba(15, 23, 42, 0.9)',
        'text-halo-width': 1.8,
      },
    })
  } else {
    map.setLayoutProperty('sat-road-labels', 'text-field', ['coalesce', nameExpr, ['get', 'ref']])
    map.setLayoutProperty('sat-place-labels', 'text-field', nameExpr)
  }

  attachOutdoorLabels(map, lang, true)

  for (const id of SAT_OVERLAY_LAYER_IDS) {
    if (map.getLayer(id)) {
      map.setLayoutProperty(id, 'visibility', vis)
    }
  }
}

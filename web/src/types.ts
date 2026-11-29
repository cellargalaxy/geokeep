export type Lang = 'zh' | 'en'
export type Theme = 'light' | 'dark'
export type MapType = 'street' | 'topo' | 'satellite2d' | 'satellite3d'
export type ViewMode = 'map' | 'table'
export type FilterMode = 'day' | 'month' | 'custom'
export type SortOrder = 'timestamp desc' | 'timestamp asc'
export type ExportFormat = 'gpx' | 'geojson'

export interface UserInfo {
  username: string
  role: 'write' | 'read'
  can_write: boolean
}

export interface PointItem {
  id: number
  timestamp: number
  latitude: number
  longitude: number
  speed?: number
  altitude?: number
  accuracy?: number
  anomaly: boolean
}

export interface PointInput {
  timestamp: number
  latitude: number
  longitude: number
  speed?: number
  altitude?: number
  accuracy?: number
}

export interface PointStats {
  point_count: number
  normal_count: number
  anomaly_count: number
  distance_meters: number
  duration_seconds: number
  simplified: boolean
}

export interface PointMapResp {
  points: PointItem[]
  segments: [number, number][][]
  stats: PointStats
}

export interface PointSelectResp {
  list: PointItem[]
  total: number
}

export interface BatchInsertResp {
  inserted: number
  skipped: number
  anomalies: number
}

export interface LocalPrefs {
  lang: Lang
  theme: Theme
  mapType: MapType
  showPoints: boolean
  showAnomalies: boolean
  showSatOverlay: boolean
  viewport?: {
    lng: number
    lat: number
    zoom: number
    pitch: number
    bearing: number
  }
}

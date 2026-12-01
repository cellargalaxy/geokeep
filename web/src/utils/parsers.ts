import type { PointInput } from '../types'

export interface ParsedTrackFile {
  format: 'gpx' | 'geojson'
  points: PointInput[]
}

export async function parseTrackFile(file: File): Promise<ParsedTrackFile> {
  return parseTrackText(await file.text())
}

export function parseTrackText(rawText: string): ParsedTrackFile {
  const text = rawText.trim()
  if (!text) {
    throw new Error('Empty file')
  }

  // 按文件内容自动识别格式，不依赖文件后缀名
  if (text.startsWith('{') || text.startsWith('[')) {
    return {
      format: 'geojson',
      points: parseGeojsonText(text),
    }
  }
  if (text.startsWith('<')) {
    return {
      format: 'gpx',
      points: parseGpxText(text),
    }
  }
  throw new Error('Unsupported file format (only .gpx and .geojson are supported)')
}

function parseGpxText(text: string): PointInput[] {
  const parser = new DOMParser()
  const doc = parser.parseFromString(text, 'application/xml')
  if (doc.querySelector('parsererror')) {
    throw new Error('Invalid GPX XML document')
  }
  const nodes = doc.querySelectorAll('trkpt, rtept, wpt')
  const points: PointInput[] = []
  nodes.forEach((node) => {
    const lat = toFiniteNumber(node.getAttribute('lat'))
    const lon = toFiniteNumber(node.getAttribute('lon'))
    if (lat === undefined || lon === undefined) return

    const timeText = node.querySelector('time')?.textContent?.trim()
    const ts = parseTimestamp(timeText)
    if (!ts) return

    const point: PointInput = { timestamp: ts, latitude: lat, longitude: lon }
    const ele = toFiniteNumber(node.querySelector('ele')?.textContent)
    if (ele !== undefined) point.altitude = ele
    const speed = toFiniteNumber(node.querySelector('speed')?.textContent)
    if (speed !== undefined && speed >= 0) point.speed = speed
    const acc = toFiniteNumber(node.querySelector('accuracy')?.textContent)
    if (acc !== undefined && acc >= 0) point.accuracy = acc
    points.push(point)
  })
  return points
}

function parseGeojsonText(text: string): PointInput[] {
  let obj: unknown
  try {
    obj = JSON.parse(text)
  } catch {
    throw new Error('Invalid JSON document')
  }
  if (!obj || typeof obj !== 'object') {
    throw new Error('Invalid GeoJSON object')
  }
  const record = obj as Record<string, unknown>
  let features: unknown[] = []
  if (record.type === 'FeatureCollection' && Array.isArray(record.features)) {
    features = record.features
  } else if (record.type === 'Feature') {
    features = [record]
  } else {
    throw new Error('JSON is not a valid GeoJSON FeatureCollection or Feature')
  }

  const points: PointInput[] = []
  for (const rawFeature of features) {
    if (!rawFeature || typeof rawFeature !== 'object' || Array.isArray(rawFeature)) continue
    const feature = rawFeature as Record<string, unknown>
    const rawGeom = feature.geometry
    if (!rawGeom || typeof rawGeom !== 'object' || Array.isArray(rawGeom)) continue
    const geom = rawGeom as Record<string, unknown>
    if (typeof geom.type !== 'string') continue
    const rawProps = feature.properties
    const props =
      rawProps && typeof rawProps === 'object' && !Array.isArray(rawProps)
        ? (rawProps as Record<string, unknown>)
        : {}

    if (geom.type === 'Point' && Array.isArray(geom.coordinates) && geom.coordinates.length >= 2) {
      const ts = extractTimestamp(props)
      if (!ts) continue
      const lon = toFiniteNumber(geom.coordinates[0])
      const lat = toFiniteNumber(geom.coordinates[1])
      if (lat === undefined || lon === undefined) continue

      const point: PointInput = { timestamp: ts, latitude: lat, longitude: lon }
      if (geom.coordinates.length >= 3) {
        const coordAlt = toFiniteNumber(geom.coordinates[2])
        if (coordAlt !== undefined) point.altitude = coordAlt
      }
      const propAlt = toFiniteNumber(props.altitude ?? props.ele)
      if (propAlt !== undefined) point.altitude = propAlt
      const propSpeed = toFiniteNumber(props.speed ?? props.velocity)
      if (propSpeed !== undefined && propSpeed >= 0) point.speed = propSpeed
      const propAcc = toFiniteNumber(props.accuracy ?? props.horizontal_accuracy)
      if (propAcc !== undefined && propAcc >= 0) point.accuracy = propAcc
      points.push(point)
    } else if (geom.type === 'LineString' && Array.isArray(geom.coordinates)) {
      const coordTimes = (props.coordTimes ?? props.timestamps) as unknown[] | undefined
      if (!Array.isArray(coordTimes)) continue
      for (let i = 0; i < geom.coordinates.length && i < coordTimes.length; i++) {
        const coord = geom.coordinates[i] as unknown[]
        if (!Array.isArray(coord) || coord.length < 2) continue
        const lon = toFiniteNumber(coord[0])
        const lat = toFiniteNumber(coord[1])
        const ts = parseTimestamp(coordTimes[i])
        if (lat === undefined || lon === undefined || !ts) continue
        const point: PointInput = { timestamp: ts, latitude: lat, longitude: lon }
        if (coord.length >= 3) {
          const coordAlt = toFiniteNumber(coord[2])
          if (coordAlt !== undefined) point.altitude = coordAlt
        }
        points.push(point)
      }
    }
  }
  return points
}

function extractTimestamp(props: Record<string, unknown>): number | null {
  for (const key of ['timestamp', 'time', 'tst', 'recorded_at']) {
    if (props[key] !== undefined && props[key] !== null) {
      const ts = parseTimestamp(props[key])
      if (ts) return ts
    }
  }
  return null
}

function parseTimestamp(raw: unknown): number | null {
  if (typeof raw === 'number' && Number.isFinite(raw) && raw > 0) {
    return raw > 10_000_000_000 ? Math.floor(raw / 1000) : Math.floor(raw)
  }
  if (typeof raw === 'string') {
    const trimmed = raw.trim()
    if (!trimmed) return null
    if (/^\d+(\.\d+)?$/.test(trimmed)) {
      const num = Number(trimmed)
      if (Number.isFinite(num) && num > 0) {
        return num > 10_000_000_000 ? Math.floor(num / 1000) : Math.floor(num)
      }
    }
    const ms = Date.parse(trimmed)
    if (Number.isFinite(ms) && ms > 0) {
      return Math.floor(ms / 1000)
    }
  }
  return null
}

function toFiniteNumber(raw: unknown): number | undefined {
  if (raw === undefined || raw === null || typeof raw === 'boolean') return undefined
  if (typeof raw === 'string') {
    const trimmed = raw.trim()
    if (!trimmed) return undefined
    const num = Number(trimmed)
    return Number.isFinite(num) ? num : undefined
  }
  if (typeof raw === 'number') {
    return Number.isFinite(raw) ? raw : undefined
  }
  return undefined
}

import assert from 'node:assert/strict'
import crypto from 'node:crypto'
import test from 'node:test'
import {
  AERIAL_MAX_SAFE_PITCH,
  DEFAULT_3D_PITCH,
  DEFAULT_VERTICAL_FOV,
  GROUND_BASE_LOOK_DISTANCE_METERS,
  GROUND_FAR_Z_METERS,
  GROUND_IMAGERY_LOD_CONFIG,
  GROUND_MIN_EYE_HEIGHT,
  GROUND_NEAR_Z_METERS,
  GROUND_TERRAIN_LOD_CONFIG,
  GROUND_VECTOR_LOD_CONFIG,
  TERRAIN_DEM_MAX_ZOOM,
  TERRAIN_EXAGGERATION,
  computeGroundLookTarget,
  computeGroundNearFarZ,
  createGroundTileZoomCalculator,
  groundEyeAltitudeMeters,
  groundLookDistanceForZoom,
  haversineMeters,
  interpolatePlaybackCoord,
  normalizeBearing,
  resolveAerialPitch,
  resolvePlaybackFollowPitch,
  resolveStyleLoadCameraAction,
  terrainToRealElevation,
  wrapBearing,
  zoomFactorToFov,
} from '../src/utils/groundCamera.ts'
import { buildMapStyle } from '../src/utils/mapStyles.ts'
import { parseTrackText } from '../src/utils/parsers.ts'
import { hashPasswordOffline, pbkdf2Sha256Fallback } from '../src/utils/password.ts'
import {
  normalizeCacheKey,
  pruneTileCacheForTest,
  registerTileCacheProtocol,
  resetTileCacheForTest,
  transformTileRequest,
} from '../src/utils/tileCache.ts'

// 为 Node 环境提供最小 GPX DOMParser 适配器，验证浏览器解析核心逻辑与缺失属性边界
class MiniXmlElement {
  constructor(tag, attrs, children, text) {
    this.tag = tag
    this.attrs = attrs
    this.children = children
    this.textContent = text
  }
  getAttribute(name) {
    return Object.prototype.hasOwnProperty.call(this.attrs, name) ? this.attrs[name] : null
  }
  querySelector(selector) {
    const tags = selector.split(',').map((s) => s.trim())
    const walk = (nodes) => {
      for (const n of nodes) {
        if (tags.includes(n.tag)) return n
        const hit = walk(n.children)
        if (hit) return hit
      }
      return null
    }
    return walk(this.children)
  }
  querySelectorAll(selector) {
    const tags = selector.split(',').map((s) => s.trim())
    const out = []
    const walk = (nodes) => {
      for (const n of nodes) {
        if (tags.includes(n.tag)) out.push(n)
        walk(n.children)
      }
    }
    walk(this.children)
    return out
  }
}

function installMiniDomParser() {
  globalThis.DOMParser = class {
    parseFromString(xml) {
      const root = new MiniXmlElement('#root', {}, [], '')
      if (!xml.includes('<gpx')) {
        root.children.push(new MiniXmlElement('parsererror', {}, [], 'parse error'))
        return root
      }
      const ptRegex = /<(trkpt|rtept|wpt)([^>]*)>([\s\S]*?)<\/\1>/g
      let match
      while ((match = ptRegex.exec(xml)) !== null) {
        const [, tag, attrStr, inner] = match
        const attrs = {}
        const attrRegex = /(\w+)\s*=\s*"([^"]*)"/g
        let am
        while ((am = attrRegex.exec(attrStr)) !== null) {
          attrs[am[1]] = am[2]
        }
        const children = []
        const childRegex = /<(time|ele|speed|accuracy)>([\s\S]*?)<\/\1>/g
        let cm
        while ((cm = childRegex.exec(inner)) !== null) {
          children.push(new MiniXmlElement(cm[1], {}, [], cm[2]))
        }
        root.children.push(new MiniXmlElement(tag, attrs, children, inner))
      }
      return root
    }
  }
}

test('parseTrackText parses GPX and rejects missing lat/lon or empty altitude', () => {
  installMiniDomParser()
  const gpx = `<?xml version="1.0" encoding="UTF-8"?>
<gpx version="1.1">
  <trk><trkseg>
    <trkpt lat="31.2304" lon="121.4737">
      <ele>128.4</ele>
      <time>2023-11-14T22:13:20Z</time>
      <extensions><speed>42.5</speed><accuracy>6.5</accuracy></extensions>
    </trkpt>
    <trkpt lat="" lon="121.4800">
      <time>2023-11-14T22:14:20Z</time>
    </trkpt>
    <trkpt lon="121.4800">
      <time>2023-11-14T22:15:20Z</time>
    </trkpt>
    <trkpt lat="31.2350" lon="121.4800">
      <ele>   </ele>
      <time>2023-11-14T22:16:20Z</time>
    </trkpt>
  </trkseg></trk>
</gpx>`

  const parsed = parseTrackText(gpx)
  assert.equal(parsed.format, 'gpx')
  assert.equal(parsed.points.length, 2)
  assert.deepEqual(parsed.points[0], {
    timestamp: 1700000000,
    latitude: 31.2304,
    longitude: 121.4737,
    altitude: 128.4,
    speed: 42.5,
    accuracy: 6.5,
  })
  assert.equal(parsed.points[1].latitude, 31.235)
  assert.equal(parsed.points[1].altitude, undefined)
})

test('parseTrackText parses GeoJSON Point/LineString and rejects null/empty coordinates', () => {
  const geojson = JSON.stringify({
    type: 'FeatureCollection',
    features: [
      {
        type: 'Feature',
        geometry: { type: 'Point', coordinates: [121.47, 31.23, null] },
        properties: { timestamp: 1700000000, speed: 30, accuracy: 5 },
      },
      {
        type: 'Feature',
        geometry: { type: 'Point', coordinates: [null, 31.24] },
        properties: { timestamp: 1700000060 },
      },
      {
        type: 'Feature',
        geometry: {
          type: 'LineString',
          coordinates: [
            [121.48, 31.24, 55.2],
            ['', 31.25],
          ],
        },
        properties: { coordTimes: ['2023-11-14T22:15:00Z', '2023-11-14T22:16:00Z'] },
      },
    ],
  })

  const parsed = parseTrackText(geojson)
  assert.equal(parsed.format, 'geojson')
  assert.equal(parsed.points.length, 2)
  assert.equal(parsed.points[0].altitude, undefined)
  assert.equal(parsed.points[0].speed, 30)
  assert.equal(parsed.points[1].altitude, 55.2)
  assert.equal(parsed.points[1].latitude, 31.24)
})

test('parseTrackText safely skips null or malformed GeoJSON features and properties', () => {
  const geojson = JSON.stringify({
    type: 'FeatureCollection',
    features: [
      null,
      'invalid-entry',
      [],
      { type: 'Feature', geometry: null, properties: { timestamp: 1700000000 } },
      { type: 'Feature', geometry: [], properties: { timestamp: 1700000000 } },
      { type: 'Feature', geometry: { type: 'Point', coordinates: [121.47, 31.23] }, properties: null },
      { type: 'Feature', geometry: { type: 'Point', coordinates: [121.47, 31.23] }, properties: ['bad'] },
      {
        type: 'Feature',
        geometry: { type: 'Point', coordinates: [121.49, 31.26, 12.5] },
        properties: { timestamp: 1700000120 },
      },
    ],
  })

  const parsed = parseTrackText(geojson)
  assert.equal(parsed.format, 'geojson')
  assert.equal(parsed.points.length, 1)
  assert.deepEqual(parsed.points[0], {
    timestamp: 1700000120,
    latitude: 31.26,
    longitude: 121.49,
    altitude: 12.5,
  })
})

test('offline PBKDF2-SHA256 matches Node crypto and shared Go verification vector', async () => {
  const saltHex = '00112233445566778899aabbccddeeff'
  const salt = new Uint8Array(Buffer.from(saltHex, 'hex'))
  const passBytes = new TextEncoder().encode('GeoKeep#2026')
  const fallbackDerived = pbkdf2Sha256Fallback(passBytes, salt, 100000, 32)
  const fallbackHex = Buffer.from(fallbackDerived).toString('hex')
  const nodeHex = crypto.pbkdf2Sync('GeoKeep#2026', salt, 100000, 32, 'sha256').toString('hex')
  assert.equal(fallbackHex, nodeHex)
  assert.equal(
    `pbkdf2_sha256$100000$${saltHex}$${fallbackHex}`,
    'pbkdf2_sha256$100000$00112233445566778899aabbccddeeff$1191a22519ee15a6e93c155f1b7eb6128e7229593db74713600fa990089b0164',
  )

  // 长密码（超过 64 字节触发 HMAC 密钥折叠）
  const longPass = 'x'.repeat(80)
  const longFallback = Buffer.from(
    pbkdf2Sha256Fallback(new TextEncoder().encode(longPass), salt, 1000, 32),
  ).toString('hex')
  const longNode = crypto.pbkdf2Sync(longPass, salt, 1000, 32, 'sha256').toString('hex')
  assert.equal(longFallback, longNode)

  // WebCrypto 主路径格式与结果校验
  const encoded = await hashPasswordOffline('GeoKeep#2026')
  const parts = encoded.split('$')
  assert.equal(parts.length, 4)
  assert.equal(parts[0], 'pbkdf2_sha256')
  assert.equal(parts[1], '100000')
  const expected = crypto
    .pbkdf2Sync('GeoKeep#2026', Buffer.from(parts[2], 'hex'), 100000, 32, 'sha256')
    .toString('hex')
  assert.equal(parts[3], expected)
})

test('tileCache normalizes OpenTopoMap mirrors and intercepts only cacheable HTTPS resources', () => {
  assert.equal(
    normalizeCacheKey('https://a.tile.opentopomap.org/14/12870/6706.png'),
    'https://tile.opentopomap.org/14/12870/6706.png',
  )
  assert.equal(
    normalizeCacheKey('https://c.tile.opentopomap.org/14/12870/6706.png'),
    'https://tile.opentopomap.org/14/12870/6706.png',
  )
  assert.equal(
    normalizeCacheKey('https://tiles.mapterhorn.com/12/3200/1600.webp'),
    'https://tiles.mapterhorn.com/12/3200/1600.webp',
  )

  assert.deepEqual(
    transformTileRequest('https://tiles.mapterhorn.com/12/3200/1600.webp', 'Tile'),
    { url: 'cached://https://tiles.mapterhorn.com/12/3200/1600.webp' },
  )
  assert.deepEqual(
    transformTileRequest('https://tiles.openfreemap.org/fonts/Noto/0-255.pbf', 'Glyphs'),
    { url: 'cached://https://tiles.openfreemap.org/fonts/Noto/0-255.pbf' },
  )
  assert.deepEqual(
    transformTileRequest('https://tiles.openfreemap.org/styles/liberty', 'Style'),
    { url: 'https://tiles.openfreemap.org/styles/liberty' },
  )
  assert.deepEqual(
    transformTileRequest('http://127.0.0.1:7675/api/points/map', 'Tile'),
    { url: 'http://127.0.0.1:7675/api/points/map' },
  )
})

function createMockIndexedDb(records) {
  let closed = false
  const mockDb = {
    objectStoreNames: { contains: () => true },
    onversionchange: null,
    onclose: null,
    get closed() {
      return closed
    },
    close() {
      closed = true
      if (this.onclose) this.onclose()
    },
    transaction(_storeName, _mode) {
      const tx = {
        oncomplete: null,
        onerror: null,
        onabort: null,
        objectStore() {
          return {
            get(key) {
              const req = { result: records.get(key), onsuccess: null, onerror: null }
              queueMicrotask(() => req.onsuccess && req.onsuccess())
              return req
            },
            put(rec) {
              records.set(rec.key, rec)
              queueMicrotask(() => tx.oncomplete && tx.oncomplete())
            },
            delete(key) {
              records.delete(key)
            },
            count() {
              const req = { result: records.size, onsuccess: null, onerror: null }
              queueMicrotask(() => req.onsuccess && req.onsuccess())
              return req
            },
            index(field) {
              return {
                openKeyCursor(range) {
                  const req = { result: null, onsuccess: null, onerror: null }
                  const matched = Array.from(records.values())
                    .filter((rec) => {
                      if (!range) return true
                      const val = rec[field]
                      return range.open ? val < range.upper : val <= range.upper
                    })
                    .sort((a, b) => a[field] - b[field])
                  let idx = 0
                  const emitNext = () => {
                    if (idx >= matched.length) {
                      req.result = null
                      if (req.onsuccess) req.onsuccess()
                      if (tx.oncomplete) tx.oncomplete()
                      return
                    }
                    const current = matched[idx++]
                    let continued = false
                    req.result = {
                      key: current[field],
                      primaryKey: current.key,
                      continue() {
                        continued = true
                        queueMicrotask(emitNext)
                      },
                    }
                    if (req.onsuccess) req.onsuccess()
                    if (!continued && tx.oncomplete) {
                      queueMicrotask(() => tx.oncomplete && tx.oncomplete())
                    }
                  }
                  queueMicrotask(emitNext)
                  return req
                },
              }
            },
          }
        },
      }
      return tx
    },
  }
  return mockDb
}

test('tileCache falls back on IndexedDB onblocked, recovers on unblock, and handles TTL/versionchange', async () => {
  const prevIndexedDb = globalThis.indexedDB
  const prevFetch = globalThis.fetch
  try {
    resetTileCacheForTest()
    const records = new Map()
    const mockDb = createMockIndexedDb(records)
    let pendingOpenReq = null
    let fetchCount = 0

    globalThis.indexedDB = {
      open() {
        const req = {
          result: mockDb,
          onupgradeneeded: null,
          onsuccess: null,
          onblocked: null,
          onerror: null,
        }
        pendingOpenReq = req
        // 模拟旧标签页占用连接触发 onblocked
        queueMicrotask(() => req.onblocked && req.onblocked())
        return req
      },
    }
    globalThis.fetch = async () => {
      fetchCount++
      const payload = new Uint8Array([fetchCount, 2, 3, 4])
      return {
        ok: true,
        status: 200,
        statusText: 'OK',
        arrayBuffer: async () => payload.buffer,
      }
    }

    let protocolHandler = null
    registerTileCacheProtocol({
      addProtocol(_name, handler) {
        protocolHandler = handler
      },
    })
    assert.ok(protocolHandler)

    // 1. 升级阻塞期间必须立刻降级走网络，不能挂死
    const res1 = await protocolHandler({
      url: 'cached://https://a.tile.opentopomap.org/10/1/1.png',
      type: 'arrayBuffer',
    })
    assert.equal(fetchCount, 1)
    assert.deepEqual(Array.from(new Uint8Array(res1.data)), [1, 2, 3, 4])

    // 2. 模拟旧标签页关闭后升级解阻，自动接回缓存连接并命中镜像归一缓存
    pendingOpenReq.onsuccess()
    const res2 = await protocolHandler({
      url: 'cached://https://a.tile.opentopomap.org/10/1/1.png',
      type: 'arrayBuffer',
    })
    assert.equal(fetchCount, 2)
    assert.deepEqual(Array.from(new Uint8Array(res2.data)), [2, 2, 3, 4])
    // 等待异步写入微任务落库
    await new Promise((r) => setTimeout(r, 10))

    // 同一瓦片经由 b 分域名访问必须直接命中缓存，不再触发网络 fetch
    const res3 = await protocolHandler({
      url: 'cached://https://b.tile.opentopomap.org/10/1/1.png',
      type: 'arrayBuffer',
    })
    assert.equal(fetchCount, 2)
    assert.deepEqual(Array.from(new Uint8Array(res3.data)), [2, 2, 3, 4])

    // 3. 超过 30 天有效期记录必须视为失效并重新拉取
    const key = normalizeCacheKey('https://a.tile.opentopomap.org/10/1/1.png')
    const expiredRec = records.get(key)
    expiredRec.savedAt = Date.now() - 31 * 24 * 60 * 60 * 1000
    const res4 = await protocolHandler({
      url: 'cached://https://c.tile.opentopomap.org/10/1/1.png',
      type: 'arrayBuffer',
    })
    assert.equal(fetchCount, 3)
    assert.deepEqual(Array.from(new Uint8Array(res4.data)), [3, 2, 3, 4])

    // 4. 收到新版升级通知时必须主动关闭旧连接，避免阻塞其他标签页
    assert.equal(mockDb.closed, false)
    mockDb.onversionchange()
    assert.equal(mockDb.closed, true)
  } finally {
    resetTileCacheForTest()
    globalThis.indexedDB = prevIndexedDb
    globalThis.fetch = prevFetch
  }
})

test('tileCache pruneOldTiles removes expired entries by savedAt and evicts oldest touched tiles above limit', async () => {
  const prevIndexedDb = globalThis.indexedDB
  const prevIdbKeyRange = globalThis.IDBKeyRange
  try {
    resetTileCacheForTest()
    const now = Date.now()
    const expiredMs = 31 * 24 * 60 * 60 * 1000
    const records = new Map([
      ['expired-1', { key: 'expired-1', data: new ArrayBuffer(4), savedAt: now - expiredMs - 2000, touchedAt: now - 10 }],
      ['expired-2', { key: 'expired-2', data: new ArrayBuffer(4), savedAt: now - expiredMs - 1000, touchedAt: now - 20 }],
      ['lru-oldest', { key: 'lru-oldest', data: new ArrayBuffer(4), savedAt: now - 1000, touchedAt: now - 5000 }],
      ['lru-second', { key: 'lru-second', data: new ArrayBuffer(4), savedAt: now - 1000, touchedAt: now - 4000 }],
      ['recent-1', { key: 'recent-1', data: new ArrayBuffer(4), savedAt: now - 1000, touchedAt: now - 3000 }],
      ['recent-2', { key: 'recent-2', data: new ArrayBuffer(4), savedAt: now - 1000, touchedAt: now - 2000 }],
      ['recent-3', { key: 'recent-3', data: new ArrayBuffer(4), savedAt: now - 1000, touchedAt: now - 1000 }],
    ])
    const mockDb = createMockIndexedDb(records)
    globalThis.IDBKeyRange = {
      upperBound(upper, open = false) {
        return { upper, open }
      },
    }
    globalThis.indexedDB = {
      open() {
        const req = {
          result: mockDb,
          onupgradeneeded: null,
          onsuccess: null,
          onblocked: null,
          onerror: null,
        }
        queueMicrotask(() => req.onsuccess && req.onsuccess())
        return req
      },
    }

    // 清理过期两条后余五条，超过上限三条时按最久未用顺序淘汰两条，仅保留最近访问的三条
    await pruneTileCacheForTest(3, 2)
    assert.deepEqual(Array.from(records.keys()).sort(), ['recent-1', 'recent-2', 'recent-3'])
  } finally {
    resetTileCacheForTest()
    globalThis.indexedDB = prevIndexedDb
    globalThis.IDBKeyRange = prevIdbKeyRange
  }
})

test('groundCamera normalizes bearing, computes optical FOV zoom, and aims horizontally at pitch 90', () => {
  assert.equal(normalizeBearing(0), 0)
  assert.equal(normalizeBearing(180), 180)
  assert.equal(normalizeBearing(-180), 180)
  assert.equal(normalizeBearing(270), -90)
  assert.equal(normalizeBearing(-270), 90)
  assert.ok(Math.abs(wrapBearing(370.5) - 10.5) < 1e-9)

  // 1x 对应默认视场角，倍镜放大时视场角严格缩小、广角时放大
  assert.ok(Math.abs(zoomFactorToFov(1) - DEFAULT_VERTICAL_FOV) < 1e-6)
  assert.ok(zoomFactorToFov(4) < zoomFactorToFov(2))
  assert.ok(zoomFactorToFov(0.7) > DEFAULT_VERTICAL_FOV)

  // 真实海拔还原应抵消地形夸张系数，眼高增量应与地形夸张系数同尺度
  assert.ok(Math.abs(terrainToRealElevation(3900 * TERRAIN_EXAGGERATION) - 3900) < 1e-6)
  assert.ok(
    Math.abs(groundEyeAltitudeMeters(3900 * TERRAIN_EXAGGERATION, 20) - (3900 + 20) * TERRAIN_EXAGGERATION) <
      1e-6,
  )
  assert.ok(
    Math.abs(
      groundEyeAltitudeMeters(1000, 1) - (1000 + GROUND_MIN_EYE_HEIGHT * TERRAIN_EXAGGERATION),
    ) < 1e-6,
  )

  // 前视瞄准距离随光学倍镜等比缩放，保证近裁剪面恒定
  assert.equal(groundLookDistanceForZoom(1), GROUND_BASE_LOOK_DISTANCE_METERS)
  assert.equal(groundLookDistanceForZoom(4), GROUND_BASE_LOOK_DISTANCE_METERS * 4)
  assert.ok(groundLookDistanceForZoom(0.7) < GROUND_BASE_LOOK_DISTANCE_METERS)

  // 90 度纯水平观测时目标海拔与眼高严格一致，向北望纬度增大、经度不变
  const north = computeGroundLookTarget({ lng: 102.9, lat: 31.1 }, 4200, 0, 90, 1000)
  assert.equal(north.targetAltitudeMeters, 4200)
  assert.ok(north.target.lat > 31.108 && north.target.lat < 31.11)
  assert.ok(Math.abs(north.target.lng - 102.9) < 1e-6)

  // 向东望经度增大，75 度俯视时目标海拔低于眼高
  const eastDown = computeGroundLookTarget({ lng: 102.9, lat: 31.1 }, 4200, 90, 75, 1000)
  assert.ok(eastDown.target.lng > 102.909 && eastDown.target.lng < 102.912)
  assert.ok(eastDown.targetAltitudeMeters < 4200 - 250)

  // 跨国际日期变更线向东望应正确归回 [-180, 180]
  const crossDateLine = computeGroundLookTarget({ lng: 179.999, lat: 0 }, 100, 90, 90, 1000)
  assert.ok(crossDateLine.target.lng < -179.9 && crossDateLine.target.lng > -180)
})

test('createGroundTileZoomCalculator keeps near and distant mountains/routes crisp and computeGroundNearFarZ locks 3m..250km', () => {
  const terrainCalc = createGroundTileZoomCalculator(
    GROUND_TERRAIN_LOD_CONFIG.lodBias,
    GROUND_TERRAIN_LOD_CONFIG.maxZoomCap,
  )
  const vectorCalc = createGroundTileZoomCalculator(
    GROUND_VECTOR_LOD_CONFIG.lodBias,
    GROUND_VECTOR_LOD_CONFIG.maxZoomCap,
  )
  const imageryCalc = createGroundTileZoomCalculator(
    GROUND_IMAGERY_LOD_CONFIG.lodBias,
    GROUND_IMAGERY_LOD_CONFIG.maxZoomCap,
  )
  // 模拟 lat=31°、1x 光学倍镜（前视 6000m，对应 mapZoom≈13.88，terrainRTT centerZoom=12.88，vector=13.88，basemap=14.88）
  const circum = 40075016.68557849 * Math.cos((31 * Math.PI) / 180)
  const center1x = GROUND_BASE_LOOK_DISTANCE_METERS / circum
  const dist1km = 1000 / circum
  const dist10km = 10000 / circum
  const dist40km = 40000 / circum

  // 90 度纯水平时 distanceToTileZ = 0，近处与远处均保持高精度且不退化到 0 级
  assert.equal(Math.floor(terrainCalc(12.88, dist1km, 0, center1x, 36.87)), GROUND_TERRAIN_LOD_CONFIG.maxZoomCap)
  assert.ok(Math.floor(terrainCalc(12.88, dist10km, 0, center1x, 36.87)) >= TERRAIN_DEM_MAX_ZOOM - 1)
  assert.ok(Math.floor(terrainCalc(12.88, dist40km, 0, center1x, 36.87)) >= 9)
  assert.ok(Math.floor(vectorCalc(13.88, dist10km, 0, center1x, 36.87)) >= 13)
  assert.ok(Math.floor(vectorCalc(13.88, dist40km, 0, center1x, 36.87)) >= 11)

  // 近处受线上实际槽位保护上限约束，避免 8x 缩放触及 MapLibre 30 槽 RenderPool 上限
  assert.equal(terrainCalc(12.88, 0, 0, center1x, 36.87), GROUND_TERRAIN_LOD_CONFIG.maxZoomCap)
  assert.equal(imageryCalc(14.88, 0, 0, center1x, 36.87), GROUND_IMAGERY_LOD_CONFIG.maxZoomCap)

  // 光学放大至 4x（前视 24km）时，40km 远峰瓦片层级应严格高于 1x（提升 2 级）
  const center4x = (GROUND_BASE_LOOK_DISTANCE_METERS * 4) / circum
  const zImg40km1x = imageryCalc(14.88, dist40km, 0, center1x, 36.87)
  const zImg40km4x = imageryCalc(14.88, dist40km, 0, center4x, 9.5)
  assert.ok(Math.abs(zImg40km4x - zImg40km1x - 2) < 1e-6)

  // 裁剪面换算：海平面时 nearZ/farZ 与 3m/250km 严格对应
  const c2c = 1350
  const nf = computeGroundNearFarZ(c2c, GROUND_BASE_LOOK_DISTANCE_METERS, 90, 0)
  assert.ok(Math.abs(nf.nearZ / (c2c / GROUND_BASE_LOOK_DISTANCE_METERS) - GROUND_NEAR_Z_METERS) < 1e-9)
  assert.ok(Math.abs(nf.farZ / (c2c / GROUND_BASE_LOOK_DISTANCE_METERS) - GROUND_FAR_Z_METERS) < 1e-6)
  // 高海拔（如 5000m 山峰）叠加 8 倍光学缩放时，farZ 必须严格大于 MapLibre 雾效海平面视线距，杜绝雾效矩阵翻转致山体发白
  const look8x = GROUND_BASE_LOOK_DISTANCE_METERS * 8
  const c2c8x = c2c * 8
  const highAlt = 5000 * TERRAIN_EXAGGERATION
  const nfHigh = computeGroundNearFarZ(c2c8x, look8x, 90, highAlt)
  const pxPerMeter8x = c2c8x / look8x
  const camToSeaPx = (look8x + highAlt / Math.cos((89.25 * Math.PI) / 180)) * pxPerMeter8x
  assert.ok(nfHigh.farZ > camToSeaPx * 2)
  assert.ok(Math.abs(nfHigh.nearZ / pxPerMeter8x - GROUND_NEAR_Z_METERS) < 1e-9)
  // 低海拔叠加 60° 向下俯视与 8 倍缩放（目标海拔深负）时，裁剪面仍保持有效正区间且保底 250km
  const downTarget = computeGroundLookTarget({ lng: 121.4, lat: 31.2 }, 50, 0, 60, look8x)
  assert.ok(downTarget.targetAltitudeMeters < -20000)
  const nfDown = computeGroundNearFarZ(c2c8x, look8x, 60, downTarget.targetAltitudeMeters)
  const slantDown = look8x / Math.sin((60 * Math.PI) / 180)
  const pxPerMeterDown = c2c8x / slantDown
  assert.ok(Math.abs(nfDown.nearZ / pxPerMeterDown - GROUND_NEAR_Z_METERS) < 1e-9)
  assert.ok(nfDown.farZ / pxPerMeterDown >= GROUND_FAR_Z_METERS - 1e-6)
  assert.ok(nfDown.farZ > nfDown.nearZ)
  // 1 倍基线距离 6km 对应 MapLibre 5 倍透视裁剪范围 30km
  assert.ok(GROUND_BASE_LOOK_DISTANCE_METERS * 5 >= 30000)
})

test('resolveAerialPitch restores safe aerial pitch when exiting ground view or avoiding 90deg clipping', () => {
  assert.equal(resolveAerialPitch(90, 52, true), 52)
  assert.equal(resolveAerialPitch(90, 86, true), AERIAL_MAX_SAFE_PITCH)
  assert.equal(resolveAerialPitch(90, undefined, true), DEFAULT_3D_PITCH)
  assert.equal(resolveAerialPitch(90, 0, true), DEFAULT_3D_PITCH)
  assert.equal(resolveAerialPitch(90, undefined, false), DEFAULT_3D_PITCH)
  assert.equal(resolveAerialPitch(0, undefined, false), DEFAULT_3D_PITCH)
  assert.equal(resolveAerialPitch(55, undefined, false), 55)
})

test('resolvePlaybackFollowPitch protects pitch recovery during autoplay and continuous scrub', () => {
  const pending = { pitch: 45, untilMs: 1520 }

  // 自动播放首帧（16ms 后，当前俯角仍在 88°）：必须跳过追随 easeTo，避免腰斩 500ms 俯角恢复动画
  const autoMid = resolvePlaybackFollowPitch(pending, 88, 1016, false)
  assert.equal(autoMid.skipEase, true)
  assert.equal(autoMid.pitch, undefined)
  assert.deepEqual(autoMid.nextPending, pending)

  // 连续拖动进度条（forceFollow=true，俯角仍在 86°）：不跳过平移，但必须持续携带目标俯角并延展窗口
  const scrubMid = resolvePlaybackFollowPitch(pending, 86, 1200, true)
  assert.equal(scrubMid.skipEase, false)
  assert.equal(scrubMid.pitch, 45)
  assert.ok(scrubMid.nextPending && scrubMid.nextPending.untilMs >= 1580)

  // 俯角收敛至目标 1° 以内后立刻结束过渡，恢复常规跟随
  const settled = resolvePlaybackFollowPitch(pending, 45.6, 1300, false)
  assert.equal(settled.skipEase, false)
  assert.equal(settled.pitch, undefined)
  assert.equal(settled.nextPending, null)

  // 超过截止时刻自动结束过渡，不永久阻塞跟随
  const expired = resolvePlaybackFollowPitch(pending, 60, 1520, false)
  assert.equal(expired.skipEase, false)
  assert.equal(expired.nextPending, null)
})

test('satellite3d style includes openmaptiles vector source and glyphs for road and label overlay', () => {
  const style = buildMapStyle('satellite3d', 'light')
  assert.equal(typeof style, 'object')
  assert.ok(style.glyphs)
  assert.ok(style.sources.basemap)
  assert.ok(style.sources.openmaptiles)
  assert.ok(style.sources.terrainDem)
  assert.ok(style.sources.hillshadeDem)
})

test('interpolatePlaybackCoord enforces 1800s/25km track gaps and never interpolates anomaly points', () => {
  assert.equal(interpolatePlaybackCoord([], 0), null)
  assert.equal(haversineMeters(31.23, 121.47, 31.23, 121.47), 0)
  // 纬度 1 度约 111.2 公里
  const oneDegLat = haversineMeters(31, 121, 32, 121)
  assert.ok(oneDegLat > 110000 && oneDegLat < 112000)

  const normalPair = [
    { latitude: 31.23, longitude: 121.47, timestamp: 1000, anomaly: false },
    { latitude: 31.24, longitude: 121.49, timestamp: 1120, anomaly: false },
  ]
  const mid = interpolatePlaybackCoord(normalPair, 0.5)
  assert.ok(mid)
  assert.ok(Math.abs(mid[0] - 121.48) < 1e-9)
  assert.ok(Math.abs(mid[1] - 31.235) < 1e-9)

  // 超过 30 分钟不插值
  const timeGapPair = [
    { latitude: 31.23, longitude: 121.47, timestamp: 1000, anomaly: false },
    { latitude: 31.24, longitude: 121.49, timestamp: 2801, anomaly: false },
  ]
  assert.deepEqual(interpolatePlaybackCoord(timeGapPair, 0.5), [121.47, 31.23])

  // 时间差 <= 30 分钟但空间距离 > 25 公里（约 33 公里）不插值
  const distGapPair = [
    { latitude: 31.0, longitude: 121.0, timestamp: 1000, anomaly: false },
    { latitude: 31.3, longitude: 121.0, timestamp: 1600, anomaly: false },
  ]
  assert.deepEqual(interpolatePlaybackCoord(distGapPair, 0.5), [121.0, 31.0])

  // 起点或终点为异常点时不插值
  const toAnomaly = [
    { latitude: 31.23, longitude: 121.47, timestamp: 1000, anomaly: false },
    { latitude: 31.24, longitude: 121.49, timestamp: 1060, anomaly: true },
  ]
  assert.deepEqual(interpolatePlaybackCoord(toAnomaly, 0.5), [121.47, 31.23])
  const fromAnomaly = [
    { latitude: 31.24, longitude: 121.49, timestamp: 1060, anomaly: true },
    { latitude: 31.23, longitude: 121.47, timestamp: 1120, anomaly: false },
  ]
  assert.deepEqual(interpolatePlaybackCoord(fromAnomaly, 0.5), [121.49, 31.24])
})

test('resolveStyleLoadCameraAction prioritizes pendingFitAfterLoad over 2D/3D transition and clears stale flags', () => {
  const fitOverTo3d = resolveStyleLoadCameraAction({
    pendingFitAfterLoad: true,
    pendingCameraTransition: 'to3d',
    didInitialFit: false,
    hasInitialViewport: true,
    hasPoints: true,
  })
  assert.deepEqual(fitOverTo3d, {
    action: 'fit',
    nextPendingFitAfterLoad: false,
    nextPendingCameraTransition: null,
    nextDidInitialFit: true,
  })

  const fitOverTo2d = resolveStyleLoadCameraAction({
    pendingFitAfterLoad: true,
    pendingCameraTransition: 'to2d',
    didInitialFit: true,
    hasInitialViewport: true,
    hasPoints: true,
  })
  assert.deepEqual(fitOverTo2d, {
    action: 'fit',
    nextPendingFitAfterLoad: false,
    nextPendingCameraTransition: null,
    nextDidInitialFit: true,
  })

  // 无点数据时先执行 3D 俯角过渡并保留待居中标记
  const emptyPointsTo3d = resolveStyleLoadCameraAction({
    pendingFitAfterLoad: true,
    pendingCameraTransition: 'to3d',
    didInitialFit: false,
    hasInitialViewport: true,
    hasPoints: false,
  })
  assert.deepEqual(emptyPointsTo3d, {
    action: 'to3d',
    nextPendingFitAfterLoad: true,
    nextPendingCameraTransition: null,
    nextDidInitialFit: false,
  })

  // 无待居中时正常执行 2D 过渡
  const plainTo2d = resolveStyleLoadCameraAction({
    pendingFitAfterLoad: false,
    pendingCameraTransition: 'to2d',
    didInitialFit: true,
    hasInitialViewport: true,
    hasPoints: true,
  })
  assert.deepEqual(plainTo2d, {
    action: 'to2d',
    nextPendingFitAfterLoad: false,
    nextPendingCameraTransition: null,
    nextDidInitialFit: true,
  })
})

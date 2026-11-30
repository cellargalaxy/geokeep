import assert from 'node:assert/strict'
import crypto from 'node:crypto'
import test from 'node:test'
import { parseTrackText } from '../src/utils/parsers.ts'
import { hashPasswordOffline, pbkdf2Sha256Fallback } from '../src/utils/password.ts'
import {
  normalizeCacheKey,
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
    transformTileRequest('http://127.0.0.1:7678/api/points/map', 'Tile'),
    { url: 'http://127.0.0.1:7678/api/points/map' },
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

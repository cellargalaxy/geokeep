import type maplibregl from 'maplibre-gl'
import type { RequestParameters, ResourceType } from 'maplibre-gl'

const PROTOCOL_NAME = 'cached'
const PROTOCOL_PREFIX = `${PROTOCOL_NAME}://`
const DB_NAME = 'geokeep_tile_cache_v1'
const STORE_NAME = 'tiles'
const DB_VERSION = 2
const TILE_TTL_MS = 30 * 24 * 60 * 60 * 1000
const TOUCH_UPDATE_INTERVAL_MS = 60 * 60 * 1000
const MAX_CACHED_TILES = 4000
const PRUNE_BATCH_SIZE = 500
const PRUNE_CHECK_INTERVAL = 200

interface CachedTileRecord {
  key: string
  data: ArrayBuffer
  savedAt: number
  touchedAt: number
}

let registered = false
let dbPromise: Promise<IDBDatabase | null> | null = null
let writeCounter = 0
let pruning = false
const inFlight = new Map<string, Promise<ArrayBuffer>>()

function openCacheDb(): Promise<IDBDatabase | null> {
  if (dbPromise) return dbPromise
  if (typeof indexedDB === 'undefined') {
    dbPromise = Promise.resolve(null)
    return dbPromise
  }
  const opening = new Promise<IDBDatabase | null>((resolve) => {
    let settled = false
    const finish = (db: IDBDatabase | null) => {
      if (settled) return
      settled = true
      resolve(db)
    }
    const attachLifecycle = (db: IDBDatabase, owner: Promise<IDBDatabase | null>) => {
      db.onversionchange = () => {
        db.close()
        if (dbPromise === owner) {
          dbPromise = null
        }
      }
      db.onclose = () => {
        if (dbPromise === owner) {
          dbPromise = null
        }
      }
    }
    try {
      const req = indexedDB.open(DB_NAME, DB_VERSION)
      req.onupgradeneeded = () => {
        const db = req.result
        const store = db.objectStoreNames.contains(STORE_NAME)
          ? req.transaction!.objectStore(STORE_NAME)
          : db.createObjectStore(STORE_NAME, { keyPath: 'key' })
        if (!store.indexNames.contains('touchedAt')) {
          store.createIndex('touchedAt', 'touchedAt', { unique: false })
        }
        if (!store.indexNames.contains('savedAt')) {
          store.createIndex('savedAt', 'savedAt', { unique: false })
        }
      }
      req.onsuccess = () => {
        const db = req.result
        if (settled) {
          // 此前因旧标签页占用触发过 onblocked 降级，升级解阻后平滑接回缓存连接
          if (dbPromise === opening || dbPromise === null) {
            const recovered = Promise.resolve(db)
            attachLifecycle(db, recovered)
            dbPromise = recovered
          } else {
            db.close()
          }
          return
        }
        attachLifecycle(db, opening)
        finish(db)
      }
      // 旧标签页未释放旧版连接导致升级阻塞时立即降级走网络，避免所有瓦片永久挂起
      req.onblocked = () => finish(null)
      req.onerror = () => finish(null)
    } catch {
      finish(null)
    }
  })
  dbPromise = opening
  return opening
}

export function resetTileCacheForTest(): void {
  registered = false
  dbPromise = null
  writeCounter = 0
  pruning = false
  inFlight.clear()
}

// 统一分域名镜像（如 a/b/c.tile.opentopomap.org），避免同一张瓦片命中不同子域重复下载
export function normalizeCacheKey(url: string): string {
  return url.replace(/^https:\/\/[a-c]\.tile\.opentopomap\.org\//, 'https://tile.opentopomap.org/')
}

async function readCachedBuffer(key: string): Promise<ArrayBuffer | null> {
  const db = await openCacheDb()
  if (!db) return null
  return new Promise((resolve) => {
    try {
      const tx = db.transaction(STORE_NAME, 'readonly')
      const req = tx.objectStore(STORE_NAME).get(key)
      req.onsuccess = () => {
        const rec = req.result as CachedTileRecord | undefined
        if (!rec || !rec.data) {
          resolve(null)
          return
        }
        const now = Date.now()
        if (now - rec.savedAt > TILE_TTL_MS) {
          resolve(null)
          return
        }
        if (now - rec.touchedAt > TOUCH_UPDATE_INTERVAL_MS) {
          void touchCachedRecord(db, rec, now)
        }
        resolve(rec.data)
      }
      req.onerror = () => resolve(null)
      tx.onerror = () => resolve(null)
      tx.onabort = () => resolve(null)
    } catch {
      resolve(null)
    }
  })
}

async function touchCachedRecord(db: IDBDatabase, rec: CachedTileRecord, now: number): Promise<void> {
  await new Promise<void>((resolve) => {
    try {
      const tx = db.transaction(STORE_NAME, 'readwrite')
      tx.objectStore(STORE_NAME).put({
        key: rec.key,
        data: rec.data,
        savedAt: rec.savedAt,
        touchedAt: now,
      } satisfies CachedTileRecord)
      tx.oncomplete = () => resolve()
      tx.onerror = () => resolve()
      tx.onabort = () => resolve()
    } catch {
      resolve()
    }
  })
}

async function writeCachedBuffer(key: string, data: ArrayBuffer): Promise<void> {
  const db = await openCacheDb()
  if (!db) return
  const now = Date.now()
  const record: CachedTileRecord = {
    key,
    data: data.slice(0),
    savedAt: now,
    touchedAt: now,
  }
  await new Promise<void>((resolve) => {
    try {
      const tx = db.transaction(STORE_NAME, 'readwrite')
      tx.objectStore(STORE_NAME).put(record)
      tx.oncomplete = () => resolve()
      tx.onerror = () => resolve()
      tx.onabort = () => resolve()
    } catch {
      resolve()
    }
  })
  writeCounter++
  if (writeCounter % PRUNE_CHECK_INTERVAL === 0) {
    void pruneOldTiles(db)
  }
}

export async function pruneTileCacheForTest(
  maxTiles = MAX_CACHED_TILES,
  pruneBatchSize = PRUNE_BATCH_SIZE,
): Promise<void> {
  const db = await openCacheDb()
  if (!db) return
  await pruneOldTiles(db, maxTiles, pruneBatchSize)
}

async function pruneOldTiles(
  db: IDBDatabase,
  maxTiles = MAX_CACHED_TILES,
  pruneBatchSize = PRUNE_BATCH_SIZE,
): Promise<void> {
  if (pruning) return
  pruning = true
  try {
    const cutoff = Date.now() - TILE_TTL_MS
    // 优先通过写入时间索引只读主键清理过期瓦片，避免把瓦片二进制数据反序列化到主线程
    await new Promise<void>((resolve) => {
      const tx = db.transaction(STORE_NAME, 'readwrite')
      const store = tx.objectStore(STORE_NAME)
      const savedIndex = store.index('savedAt')
      const cursorReq = savedIndex.openKeyCursor(IDBKeyRange.upperBound(cutoff, true))
      cursorReq.onsuccess = () => {
        const cursor = cursorReq.result
        if (!cursor) return
        store.delete(cursor.primaryKey)
        cursor.continue()
      }
      tx.oncomplete = () => resolve()
      tx.onerror = () => resolve()
      tx.onabort = () => resolve()
    })

    const count = await new Promise<number>((resolve) => {
      const tx = db.transaction(STORE_NAME, 'readonly')
      const req = tx.objectStore(STORE_NAME).count()
      req.onsuccess = () => resolve(req.result)
      req.onerror = () => resolve(0)
      tx.onabort = () => resolve(0)
    })
    if (count <= maxTiles) return

    const toDelete = Math.max(pruneBatchSize, count - maxTiles)
    await new Promise<void>((resolve) => {
      const tx = db.transaction(STORE_NAME, 'readwrite')
      const store = tx.objectStore(STORE_NAME)
      const index = store.index('touchedAt')
      let deleted = 0
      const cursorReq = index.openKeyCursor()
      cursorReq.onsuccess = () => {
        const cursor = cursorReq.result
        if (!cursor || deleted >= toDelete) return
        store.delete(cursor.primaryKey)
        deleted++
        cursor.continue()
      }
      tx.oncomplete = () => resolve()
      tx.onerror = () => resolve()
      tx.onabort = () => resolve()
    })
  } catch {
    // 清理异常不影响主流程
  } finally {
    pruning = false
  }
}

async function fetchAndCache(realUrl: string, cacheKey: string): Promise<ArrayBuffer> {
  const existing = inFlight.get(cacheKey)
  if (existing) {
    return existing
  }

  // 共享下载不绑定单个请求的中止信号，避免地形源与阴影源或微调视野互相打断，同时让慢源瓦片完成落库复用
  const task = (async () => {
    const resp = await fetch(realUrl)
    if (!resp.ok) {
      throw new Error(`HTTP ${resp.status} ${resp.statusText}`)
    }
    const buf = await resp.arrayBuffer()
    if (buf.byteLength > 0) {
      void writeCachedBuffer(cacheKey, buf)
    }
    return buf
  })()

  inFlight.set(cacheKey, task)
  try {
    return await task
  } finally {
    if (inFlight.get(cacheKey) === task) {
      inFlight.delete(cacheKey)
    }
  }
}

function decodeForRequestType(buf: ArrayBuffer, type: RequestParameters['type']): unknown {
  if (type === 'json') {
    return JSON.parse(new TextDecoder().decode(buf))
  }
  if (type === 'string') {
    return new TextDecoder().decode(buf)
  }
  // 复制一份独立 ArrayBuffer，避免跨 Worker 传输后原缓冲区被 detach
  return buf.slice(0)
}

export function registerTileCacheProtocol(maplibre: typeof maplibregl): void {
  if (registered) return
  registered = true

  maplibre.addProtocol(PROTOCOL_NAME, async (params) => {
    const realUrl = params.url.slice(PROTOCOL_PREFIX.length)
    const cacheKey = normalizeCacheKey(realUrl)

    const cached = await readCachedBuffer(cacheKey)
    if (cached) {
      return { data: decodeForRequestType(cached, params.type) }
    }

    const buf = await fetchAndCache(realUrl, cacheKey)
    return { data: decodeForRequestType(buf, params.type) }
  })
}

export function transformTileRequest(url: string, resourceType?: ResourceType): RequestParameters {
  if (
    url.startsWith('https://') &&
    (resourceType === 'Tile' ||
      resourceType === 'Glyphs' ||
      resourceType === 'SpriteImage' ||
      resourceType === 'SpriteJSON')
  ) {
    return { url: `${PROTOCOL_PREFIX}${url}` }
  }
  return { url }
}

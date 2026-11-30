import type {
  BatchInsertResp,
  ExportFormat,
  PointInput,
  PointMapResp,
  PointSelectResp,
  SortOrder,
  UserInfo,
} from './types'

interface ApiEnvelope<T> {
  code: number
  msg: string
  data: T
}

export class ApiError extends Error {
  code: number
  constructor(code: number, message: string) {
    super(message)
    this.code = code
  }
}

async function requestJson<T>(url: string, options?: RequestInit): Promise<T> {
  const resp = await fetch(url, {
    credentials: 'same-origin',
    ...options,
    headers: {
      'Content-Type': 'application/json',
      ...(options?.headers ?? {}),
    },
  })
  let envelope: ApiEnvelope<T>
  try {
    envelope = (await resp.json()) as ApiEnvelope<T>
  } catch {
    throw new ApiError(resp.status || 500, `Request failed (${resp.status} ${resp.statusText})`.trim())
  }
  if (envelope.code !== 200) {
    throw new ApiError(envelope.code, envelope.msg || `Request failed (${envelope.code})`)
  }
  return envelope.data
}

export function apiLogin(username: string, password: string): Promise<UserInfo> {
  return requestJson<UserInfo>('./api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ username, password }),
  })
}

export function apiLogout(): Promise<null> {
  return requestJson<null>('./api/auth/logout', { method: 'POST' })
}

export function apiMe(): Promise<UserInfo> {
  return requestJson<UserInfo>('./api/auth/me', { method: 'GET' })
}

export function apiQueryMap(params: {
  start_time: number
  end_time: number
  include_anomaly: boolean
}): Promise<PointMapResp> {
  return requestJson<PointMapResp>('./api/points/map', {
    method: 'POST',
    body: JSON.stringify(params),
  })
}

export function apiSelectPoints(params: {
  start_time: number
  end_time: number
  include_anomaly: boolean
  sort: SortOrder
  page: number
  page_size: number
}): Promise<PointSelectResp> {
  return requestJson<PointSelectResp>('./api/points/select', {
    method: 'POST',
    body: JSON.stringify(params),
  })
}

export function apiQueryCalendar(params: {
  year: number
  month: number
  tz_offset_min: number
  include_anomaly: boolean
}): Promise<{ dates: string[] }> {
  return requestJson<{ dates: string[] }>('./api/points/calendar', {
    method: 'POST',
    body: JSON.stringify(params),
  })
}

export function apiBatchInsert(points: PointInput[]): Promise<BatchInsertResp> {
  return requestJson<BatchInsertResp>('./api/points/batch', {
    method: 'POST',
    body: JSON.stringify({ points }),
  })
}

export function apiDeletePoints(ids: number[]): Promise<{ deleted: number }> {
  return requestJson<{ deleted: number }>('./api/points/delete', {
    method: 'POST',
    body: JSON.stringify({ ids }),
  })
}

export function buildExportUrl(params: {
  start_time: number
  end_time: number
  include_anomaly: boolean
  format: ExportFormat
}): string {
  const query = new URLSearchParams()
  if (params.start_time > 0) query.set('start_time', String(params.start_time))
  if (params.end_time > 0) query.set('end_time', String(params.end_time))
  query.set('include_anomaly', params.include_anomaly ? 'true' : 'false')
  query.set('format', params.format)
  return `./api/points/export?${query.toString()}`
}

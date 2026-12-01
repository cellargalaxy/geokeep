export const TERRAIN_EXAGGERATION = 1.3
export const TERRAIN_DEM_MAX_ZOOM = 12
export const DEFAULT_3D_PITCH = 45
export const AERIAL_MAX_SAFE_PITCH = 75
export const DEFAULT_VERTICAL_FOV = 36.87
export const GROUND_DEFAULT_PITCH = 90
export const GROUND_MIN_PITCH = 60
export const GROUND_MAX_PITCH = 90
export const GROUND_DEFAULT_EYE_HEIGHT = 20
export const GROUND_MIN_EYE_HEIGHT = 5
export const GROUND_MAX_EYE_HEIGHT = 300
export const GROUND_DEFAULT_ZOOM = 1
export const GROUND_MIN_ZOOM = 0.7
export const GROUND_MAX_ZOOM = 8
// 地形 RTT 瓦片上限控制在 13 级并留出偏置，确保即便 8 倍光学缩放时渲染瓦片数也安全低于 MapLibre 30 槽 RenderPool 上限
export const GROUND_TERRAIN_LOD_CONFIG = { lodBias: 0.35, maxZoomCap: 13 } as const
export const GROUND_HILLSHADE_LOD_CONFIG = { lodBias: 0.35, maxZoomCap: TERRAIN_DEM_MAX_ZOOM } as const
export const GROUND_IMAGERY_LOD_CONFIG = { lodBias: 0.8, maxZoomCap: 15 } as const
export const GROUND_VECTOR_LOD_CONFIG = { lodBias: 0, maxZoomCap: 14 } as const
// 前视瞄准基线距离设在 6 公里（随光学倍镜等比缩放）：
// 1. MapLibre 图标/山峰地名在 5 倍中心距外会被透视阈值剔除，6 公里基线可让 1 倍视角下 30 公里内标注完整展示；
// 2. 常规 14 级附近缩放层级能保证远处山体贴图上的道路、步道与轨迹线宽度保持可见像素，不再因过细而消失；
// 3. 配合 transform.overrideNearFarZ 将近裁剪面固定在 3 米、远裁剪面固定在 250 公里，避免近处山坡穿模并提升深度精度。
export const GROUND_BASE_LOOK_DISTANCE_METERS = 6000
export const GROUND_LOOK_DISTANCE_METERS = GROUND_BASE_LOOK_DISTANCE_METERS
export const GROUND_NEAR_Z_METERS = 3
export const GROUND_FAR_Z_METERS = 250000

const EARTH_RADIUS_METERS = 6378137
const MEAN_EARTH_RADIUS_METERS = 6371000
export const PLAYBACK_TRACK_GAP_SECONDS = 1800
export const PLAYBACK_TRACK_GAP_METERS = 25000

export function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value))
}

export function haversineMeters(
  lat1: number,
  lon1: number,
  lat2: number,
  lon2: number,
): number {
  if (lat1 === lat2 && lon1 === lon2) {
    return 0
  }
  const lat1Rad = (lat1 * Math.PI) / 180
  const lat2Rad = (lat2 * Math.PI) / 180
  const dLat = ((lat2 - lat1) * Math.PI) / 180
  const dLon = ((lon2 - lon1) * Math.PI) / 180
  const sinLat = Math.sin(dLat / 2)
  const sinLon = Math.sin(dLon / 2)
  const a = clamp(
    sinLat * sinLat + Math.cos(lat1Rad) * Math.cos(lat2Rad) * sinLon * sinLon,
    0,
    1,
  )
  return 2 * MEAN_EARTH_RADIUS_METERS * Math.asin(Math.sqrt(a))
}

export interface PlaybackCoordPoint {
  latitude: number
  longitude: number
  timestamp: number
  anomaly?: boolean
}

// 计算轨迹回放光标坐标：遵循与后端一致的 30 分钟 / 25 公里断段规则，且不对异常漂移点做线性插值
export function interpolatePlaybackCoord(
  points: readonly PlaybackCoordPoint[],
  progress: number,
): [number, number] | null {
  if (points.length === 0) return null
  const clampedProgress = clamp(progress, 0, points.length - 1)
  const idx = Math.floor(clampedProgress)
  const nextIdx = Math.min(points.length - 1, idx + 1)
  const a = points[idx]
  const b = points[nextIdx]
  if (
    idx === nextIdx ||
    Boolean(a.anomaly) ||
    Boolean(b.anomaly) ||
    b.timestamp - a.timestamp > PLAYBACK_TRACK_GAP_SECONDS ||
    haversineMeters(a.latitude, a.longitude, b.latitude, b.longitude) > PLAYBACK_TRACK_GAP_METERS
  ) {
    return [a.longitude, a.latitude]
  }
  const frac = clampedProgress - idx
  return [
    a.longitude + (b.longitude - a.longitude) * frac,
    a.latitude + (b.latitude - a.latitude) * frac,
  ]
}

export type PendingCameraTransition = 'to3d' | 'to2d' | null

export interface StyleLoadCameraState {
  pendingFitAfterLoad: boolean
  pendingCameraTransition: PendingCameraTransition
  didInitialFit: boolean
  hasInitialViewport: boolean
  hasPoints: boolean
}

export interface StyleLoadCameraDecision {
  action: 'fit' | 'to3d' | 'to2d' | 'none'
  nextPendingFitAfterLoad: boolean
  nextPendingCameraTransition: PendingCameraTransition
  nextDidInitialFit: boolean
}

// 底图样式加载完成后的视角动作决策：有待居中数据请求时优先 fitToData（其内部已处理目标 2D/3D 俯角），避免被维度切换吞掉并残留脏标志
export function resolveStyleLoadCameraAction(
  state: StyleLoadCameraState,
): StyleLoadCameraDecision {
  if (state.pendingFitAfterLoad && state.hasPoints) {
    return {
      action: 'fit',
      nextPendingFitAfterLoad: false,
      nextPendingCameraTransition: null,
      nextDidInitialFit: true,
    }
  }
  if (state.pendingCameraTransition === 'to3d') {
    return {
      action: 'to3d',
      nextPendingFitAfterLoad: state.pendingFitAfterLoad,
      nextPendingCameraTransition: null,
      nextDidInitialFit: state.didInitialFit,
    }
  }
  if (state.pendingCameraTransition === 'to2d') {
    return {
      action: 'to2d',
      nextPendingFitAfterLoad: state.pendingFitAfterLoad,
      nextPendingCameraTransition: null,
      nextDidInitialFit: state.didInitialFit,
    }
  }
  if (!state.didInitialFit && !state.hasInitialViewport && state.hasPoints) {
    return {
      action: 'fit',
      nextPendingFitAfterLoad: false,
      nextPendingCameraTransition: null,
      nextDidInitialFit: true,
    }
  }
  return {
    action: 'none',
    nextPendingFitAfterLoad: state.pendingFitAfterLoad,
    nextPendingCameraTransition: state.pendingCameraTransition,
    nextDidInitialFit: state.didInitialFit,
  }
}

// 计算退出定点观景或执行空中居中/回放时的安全三维俯视角度，避免保留 90° 平视在贴地模式下穿入山体
export function resolveAerialPitch(
  currentPitch: number,
  savedOrbitPitch?: number,
  exitingGroundView = false,
): number {
  if (exitingGroundView) {
    if (savedOrbitPitch !== undefined && Number.isFinite(savedOrbitPitch) && savedOrbitPitch > 0) {
      return Math.min(savedOrbitPitch, AERIAL_MAX_SAFE_PITCH)
    }
    return DEFAULT_3D_PITCH
  }
  if (!Number.isFinite(currentPitch) || currentPitch <= 0 || currentPitch >= 80) {
    return DEFAULT_3D_PITCH
  }
  return currentPitch
}

export interface PendingAerialPitchTransition {
  pitch: number
  untilMs: number
}

// 在三维俯角恢复过渡窗口内协调后续镜头跟随，防止自动播放首帧或连续拖动进度条打断未完成的俯角动画
export function resolvePlaybackFollowPitch(
  pending: PendingAerialPitchTransition | null,
  currentPitch: number,
  nowMs: number,
  forceFollow: boolean,
): {
  skipEase: boolean
  pitch?: number
  nextPending: PendingAerialPitchTransition | null
} {
  if (!pending) {
    return { skipEase: false, nextPending: null }
  }
  const settled = Number.isFinite(currentPitch) && Math.abs(currentPitch - pending.pitch) <= 1
  if (settled || nowMs >= pending.untilMs) {
    return { skipEase: false, nextPending: null }
  }
  if (!forceFollow) {
    return { skipEase: true, nextPending: pending }
  }
  return {
    skipEase: false,
    pitch: pending.pitch,
    nextPending: { pitch: pending.pitch, untilMs: Math.max(pending.untilMs, nowMs + 380) },
  }
}

export function wrapBearing(deg: number): number {
  let val = (((deg + 180) % 360) + 360) % 360 - 180
  if (val === -180) val = 180
  return val
}

export function normalizeBearing(deg: number): number {
  const rounded = Math.round(wrapBearing(deg))
  return rounded === -180 ? 180 : rounded
}

export function zoomFactorToFov(zoomFactor: number): number {
  const clamped = clamp(zoomFactor, GROUND_MIN_ZOOM, GROUND_MAX_ZOOM)
  const halfDefaultRad = ((DEFAULT_VERTICAL_FOV * Math.PI) / 180) / 2
  const fovRad = 2 * Math.atan(Math.tan(halfDefaultRad) / clamped)
  return (fovRad * 180) / Math.PI
}

export function groundLookDistanceForZoom(zoomFactor: number): number {
  const clamped = clamp(zoomFactor, GROUND_MIN_ZOOM, GROUND_MAX_ZOOM)
  return GROUND_BASE_LOOK_DISTANCE_METERS * clamped
}

export function terrainToRealElevation(terrainElevationMeters: number): number {
  if (!Number.isFinite(terrainElevationMeters)) return 0
  return terrainElevationMeters / TERRAIN_EXAGGERATION
}

export function groundEyeAltitudeMeters(
  terrainElevationMeters: number,
  eyeHeightMeters: number,
): number {
  const base = Number.isFinite(terrainElevationMeters) ? terrainElevationMeters : 0
  const eye = clamp(eyeHeightMeters, GROUND_MIN_EYE_HEIGHT, GROUND_MAX_EYE_HEIGHT)
  return base + eye * TERRAIN_EXAGGERATION
}

const MAPLIBRE_MAX_HORIZON_DEG = 89.25

// 计算定点地面观景的近/远裁剪面（像素单位）：
// 1. 近裁剪面锁定在 3 米，防止 6 公里前视距下默认近裁剪面切穿近坡；
// 2. MapLibre 的雾效透视矩阵以 cameraToSeaLevelDistance = slant + elevation / cos(min(pitch, 89.25°)) 为近面、farZ 为远面，
//    若 farZ 小于 cameraToSeaLevelDistance，雾效矩阵会发生近远翻转导致地形雾深度溢出、整片山体瞬间发白；
//    因此远裁剪面必须严格高于 cameraToSeaLevelDistance（取 2.5 倍并保底 250 公里）。
export function computeGroundNearFarZ(
  cameraToCenterDistance: number,
  lookDistanceMeters: number,
  pitchDeg: number,
  targetAltitudeMeters = 0,
): { nearZ: number; farZ: number } {
  const clampedPitch = clamp(pitchDeg, GROUND_MIN_PITCH, GROUND_MAX_PITCH)
  const pitchRad = (clampedPitch * Math.PI) / 180
  const slantMeters = Math.max(1, lookDistanceMeters / Math.max(0.1, Math.sin(pitchRad)))
  const limitedPitchRad = (Math.min(clampedPitch, MAPLIBRE_MAX_HORIZON_DEG) * Math.PI) / 180
  const safeAlt = Number.isFinite(targetAltitudeMeters) ? targetAltitudeMeters : 0
  const camToSeaLevelMeters = Math.max(
    slantMeters / 2,
    slantMeters + safeAlt / Math.cos(limitedPitchRad),
  )
  const farMeters = Math.max(GROUND_FAR_Z_METERS, camToSeaLevelMeters * 2.5)
  const pxPerMeter = Math.max(1e-6, cameraToCenterDistance / slantMeters)
  return {
    nearZ: GROUND_NEAR_Z_METERS * pxPerMeter,
    farZ: farMeters * pxPerMeter,
  }
}

export type GroundTileZoomCalculator = (
  requestedCenterZoom: number,
  distanceToTile2D: number,
  distanceToTileZ: number,
  distanceToCenter3D: number,
  cameraVerticalFOV: number,
) => number

// 定点地面水平观景专用瓦片精细度计算：
// MapLibre 默认算法在 90° 平视时因 cos(90°) 趋近于 0 会将所有远景瓦片退化到 0 级；
// 远处山体立面近似垂直于水平视线，应按三维距离与中心瞄准距离之比决定瓦片层级，
// 近处仅受 maxZoomCap 约束（不再被中心距封顶），确保近坡、远峰、路网与轨迹均保持清晰
export function createGroundTileZoomCalculator(
  lodBias = 0,
  maxZoomCap?: number,
): GroundTileZoomCalculator {
  return (requestedCenterZoom, distanceToTile2D, distanceToTileZ, distanceToCenter3D) => {
    const distTile3D = Math.hypot(distanceToTile2D, distanceToTileZ)
    const minDist = distanceToCenter3D > 0 ? distanceToCenter3D / 64 : 1e-9
    const effectiveDist = Math.max(distTile3D, minDist)
    let desired = requestedCenterZoom - lodBias
    if (effectiveDist > 0 && distanceToCenter3D > 0) {
      desired = requestedCenterZoom + Math.log2(distanceToCenter3D / effectiveDist) - lodBias
    }
    if (maxZoomCap !== undefined) {
      desired = Math.min(desired, maxZoomCap)
    }
    return Math.max(0, desired)
  }
}

export interface GroundLookTarget {
  target: { lng: number; lat: number }
  targetAltitudeMeters: number
}

// 计算从地面观测点沿指定方位角与俯视角望向远方的目标点与目标海拔，供相机定机位旋转与光学缩放使用
export function computeGroundLookTarget(
  origin: { lng: number; lat: number },
  eyeAltitudeMeters: number,
  bearingDeg: number,
  pitchDeg: number,
  lookDistanceMeters = GROUND_LOOK_DISTANCE_METERS,
): GroundLookTarget {
  const lat1 = (origin.lat * Math.PI) / 180
  const lng1 = (origin.lng * Math.PI) / 180
  const brng = (bearingDeg * Math.PI) / 180
  const angDist = lookDistanceMeters / EARTH_RADIUS_METERS

  const sinLat1 = Math.sin(lat1)
  const cosLat1 = Math.cos(lat1)
  const sinAng = Math.sin(angDist)
  const cosAng = Math.cos(angDist)

  const sinLat2 = clamp(sinLat1 * cosAng + cosLat1 * sinAng * Math.cos(brng), -1, 1)
  const lat2 = Math.asin(sinLat2)
  const lng2 =
    lng1 + Math.atan2(Math.sin(brng) * sinAng * cosLat1, cosAng - sinLat1 * sinLat2)

  let lngDeg = (lng2 * 180) / Math.PI
  lngDeg = ((((lngDeg + 180) % 360) + 360) % 360) - 180
  const latDeg = (lat2 * 180) / Math.PI

  const clampedPitch = clamp(pitchDeg, GROUND_MIN_PITCH, GROUND_MAX_PITCH)
  const downRad = ((90 - clampedPitch) * Math.PI) / 180
  const targetAltitudeMeters = eyeAltitudeMeters - lookDistanceMeters * Math.tan(downRad)

  return {
    target: { lng: lngDeg, lat: latDeg },
    targetAltitudeMeters,
  }
}

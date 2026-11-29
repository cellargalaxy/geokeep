import type { LocalPrefs } from '../types'

const PREFS_KEY = 'geokeep_prefs_v1'

const defaultPrefs: LocalPrefs = {
  lang: 'zh',
  theme: 'light',
  mapType: 'street',
  showPoints: false,
  showAnomalies: false,
  showSatOverlay: true,
}

export function loadPrefs(): LocalPrefs {
  try {
    const raw = localStorage.getItem(PREFS_KEY)
    if (!raw) return { ...defaultPrefs }
    const parsed = JSON.parse(raw) as Partial<LocalPrefs>
    return {
      lang: parsed.lang === 'en' ? 'en' : 'zh',
      theme: parsed.theme === 'dark' ? 'dark' : 'light',
      mapType:
        parsed.mapType === 'topo' ||
        parsed.mapType === 'satellite2d' ||
        parsed.mapType === 'satellite3d'
          ? parsed.mapType
          : 'street',
      showPoints: Boolean(parsed.showPoints),
      showAnomalies: Boolean(parsed.showAnomalies),
      showSatOverlay: parsed.showSatOverlay !== undefined ? Boolean(parsed.showSatOverlay) : true,
      viewport: parsed.viewport,
    }
  } catch {
    return { ...defaultPrefs }
  }
}

export function savePrefs(prefs: LocalPrefs): void {
  try {
    localStorage.setItem(PREFS_KEY, JSON.stringify(prefs))
  } catch {
    // 忽略隐私模式下本地存储写入受限
  }
}

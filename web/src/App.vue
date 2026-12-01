<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import {
  ApiError,
  apiDeletePoints,
  apiLogin,
  apiLogout,
  apiMe,
  apiQueryMap,
  apiSelectPoints,
  buildExportUrl,
} from './api'
import CalendarPopup from './components/CalendarPopup.vue'
import ImportModal from './components/ImportModal.vue'
import MapView from './components/MapView.vue'
import PasswordHashModal from './components/PasswordHashModal.vue'
import TableView from './components/TableView.vue'
import { t } from './i18n'
import type {
  ExportFormat,
  FilterMode,
  LocalPrefs,
  MapType,
  PointItem,
  PointStats,
  SortOrder,
  UserInfo,
  ViewMode,
} from './types'
import { loadPrefs, savePrefs } from './utils/prefs'

const prefs = reactive<LocalPrefs>(loadPrefs())
const user = ref<UserInfo | null>(null)
const authChecked = ref(false)
const loginForm = reactive({ username: '', password: '' })
const loginLoading = ref(false)
const loginError = ref('')

const viewMode = ref<ViewMode>('map')
const filterMode = ref<FilterMode>('day')
const sortOrder = ref<SortOrder>('timestamp desc')

const todayStr = formatDateLocal(new Date())
const selectedDate = ref(todayStr)
const selectedMonth = ref(todayStr.slice(0, 7))
const customStart = ref(`${todayStr}T00:00`)
const customEnd = ref(`${todayStr}T23:59`)

const showCalendar = ref(false)
const showImportModal = ref(false)
const showHashModal = ref(false)
const showExportMenu = ref(false)
const toastMessage = ref('')

const mapLoading = ref(false)
const mapPoints = ref<PointItem[]>([])
const mapSegments = ref<[number, number][][]>([])
const mapStats = ref<PointStats>({
  point_count: 0,
  normal_count: 0,
  anomaly_count: 0,
  distance_meters: 0,
  duration_seconds: 0,
  simplified: false,
})
const fitTrigger = ref(0)
let needFitNextMapLoad = false
let mapReqSeq = 0
let tableReqSeq = 0

const tableLoading = ref(false)
const tableList = ref<PointItem[]>([])
const tableTotal = ref(0)
const tablePage = ref(1)
const tablePageSize = 50

const mapTypes: { value: MapType; labelKey: 'mapStreet' | 'mapTopo' | 'mapSat2d' | 'mapSat3d' }[] = [
  { value: 'street', labelKey: 'mapStreet' },
  { value: 'topo', labelKey: 'mapTopo' },
  { value: 'satellite2d', labelKey: 'mapSat2d' },
  { value: 'satellite3d', labelKey: 'mapSat3d' },
]

function formatDateLocal(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

const timeRange = computed<{ start: number; end: number }>(() => {
  if (filterMode.value === 'day') {
    const start = new Date(`${selectedDate.value}T00:00:00`)
    const end = new Date(`${selectedDate.value}T23:59:59`)
    return {
      start: Math.floor(start.getTime() / 1000),
      end: Math.floor(end.getTime() / 1000),
    }
  }
  if (filterMode.value === 'month') {
    const validMonth = /^\d{4}-\d{2}$/.test(selectedMonth.value)
      ? selectedMonth.value
      : formatDateLocal(new Date()).slice(0, 7)
    const [y, m] = validMonth.split('-').map(Number)
    const start = new Date(y, m - 1, 1, 0, 0, 0)
    const end = new Date(y, m, 0, 23, 59, 59)
    return {
      start: Math.floor(start.getTime() / 1000),
      end: Math.floor(end.getTime() / 1000),
    }
  }
  const s = customStart.value ? Math.floor(new Date(customStart.value).getTime() / 1000) : 0
  // datetime-local 默认只精确到分钟，补齐到第 59 秒避免漏掉结束分钟内的位置点
  const endRaw = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(customEnd.value)
    ? `${customEnd.value}:59`
    : customEnd.value
  const e = endRaw ? Math.floor(new Date(endRaw).getTime() / 1000) : 0
  return {
    start: Number.isFinite(s) ? s : 0,
    end: Number.isFinite(e) ? e : 0,
  }
})

function applyTheme() {
  document.documentElement.dataset.theme = prefs.theme
}

function showToast(msg: string) {
  toastMessage.value = msg
  setTimeout(() => {
    if (toastMessage.value === msg) toastMessage.value = ''
  }, 3000)
}

async function checkAuth() {
  try {
    user.value = await apiMe()
  } catch {
    user.value = null
  } finally {
    authChecked.value = true
  }
}

async function handleLogin() {
  if (!loginForm.username || !loginForm.password || loginLoading.value) return
  loginLoading.value = true
  loginError.value = ''
  try {
    user.value = await apiLogin(loginForm.username, loginForm.password)
    loginForm.password = ''
    await refreshCurrentView()
  } catch (err) {
    loginError.value = err instanceof Error ? err.message : String(err)
  } finally {
    loginLoading.value = false
  }
}

async function handleLogout() {
  try {
    await apiLogout()
  } finally {
    user.value = null
    mapPoints.value = []
    mapSegments.value = []
    tableList.value = []
  }
}

async function loadMapData() {
  if (!user.value) return
  const seq = ++mapReqSeq
  mapLoading.value = true
  try {
    const res = await apiQueryMap({
      start_time: timeRange.value.start,
      end_time: timeRange.value.end,
      include_anomaly: prefs.showAnomalies,
    })
    if (seq !== mapReqSeq) return
    mapPoints.value = res.points ?? []
    mapSegments.value = res.segments ?? []
    mapStats.value = res.stats
    if (needFitNextMapLoad) {
      needFitNextMapLoad = false
      if (mapPoints.value.length > 0) {
        fitTrigger.value++
      }
    }
  } catch (err) {
    if (seq !== mapReqSeq) return
    handleApiError(err)
  } finally {
    if (seq === mapReqSeq) {
      mapLoading.value = false
    }
  }
}

async function loadTableData() {
  if (!user.value) return
  const seq = ++tableReqSeq
  tableLoading.value = true
  try {
    const res = await apiSelectPoints({
      start_time: timeRange.value.start,
      end_time: timeRange.value.end,
      include_anomaly: prefs.showAnomalies,
      sort: sortOrder.value,
      page: tablePage.value,
      page_size: tablePageSize,
    })
    if (seq !== tableReqSeq) return
    tableList.value = res.list ?? []
    tableTotal.value = res.total ?? 0
  } catch (err) {
    if (seq !== tableReqSeq) return
    handleApiError(err)
  } finally {
    if (seq === tableReqSeq) {
      tableLoading.value = false
    }
  }
}

function handleApiError(err: unknown) {
  if (err instanceof ApiError && err.code === 401) {
    user.value = null
    return
  }
  showToast(err instanceof Error ? err.message : String(err))
}

async function refreshCurrentView() {
  if (!user.value) return
  if (viewMode.value === 'map') {
    await loadMapData()
  } else {
    await loadTableData()
  }
}

function onCalendarSelect(dateStr: string) {
  selectedDate.value = dateStr
  selectedMonth.value = dateStr.slice(0, 7)
  filterMode.value = 'day'
  showCalendar.value = false
}

async function triggerExport(format: ExportFormat) {
  showExportMenu.value = false
  const { start, end } = timeRange.value
  if (start > 0 && end > 0 && start > end) {
    showToast(t(prefs.lang, 'invalidTimeRange'))
    return
  }
  try {
    await apiMe()
  } catch (err) {
    handleApiError(err)
    return
  }
  const url = buildExportUrl({
    start_time: start,
    end_time: end,
    include_anomaly: prefs.showAnomalies,
    format,
  })
  const link = document.createElement('a')
  link.href = url
  link.style.display = 'none'
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
}

function applyCustomRange() {
  tablePage.value = 1
  needFitNextMapLoad = true
  if (viewMode.value !== 'map') {
    mapPoints.value = []
    mapSegments.value = []
  }
  void refreshCurrentView()
}

function onImportUnauthorized() {
  showImportModal.value = false
  user.value = null
}

async function handleDeleteIds(ids: number[]) {
  try {
    const res = await apiDeletePoints(ids)
    showToast(t(prefs.lang, 'deletedDone', { count: res.deleted }))
    await loadTableData()
    // 删空末页后自动回退到有效末页，避免停留在空白越界页码
    if (tableList.value.length === 0 && tablePage.value > 1) {
      tablePage.value = Math.max(1, Math.ceil(tableTotal.value / tablePageSize))
      await loadTableData()
    }
  } catch (err) {
    handleApiError(err)
  }
}

function onViewportChange(vp: NonNullable<LocalPrefs['viewport']>) {
  prefs.viewport = vp
}

watch(
  prefs,
  () => {
    applyTheme()
    savePrefs({ ...prefs })
  },
  { deep: true },
)

watch([filterMode, selectedDate, selectedMonth], () => {
  if (filterMode.value === 'month' && !/^\d{4}-\d{2}$/.test(selectedMonth.value)) {
    selectedMonth.value = formatDateLocal(new Date()).slice(0, 7)
    return
  }
  tablePage.value = 1
  needFitNextMapLoad = true
  if (viewMode.value !== 'map') {
    mapPoints.value = []
    mapSegments.value = []
  }
  void refreshCurrentView()
})

watch([viewMode, () => prefs.showAnomalies, sortOrder], () => {
  tablePage.value = 1
  void refreshCurrentView()
})

onMounted(async () => {
  applyTheme()
  await checkAuth()
  if (user.value) {
    await refreshCurrentView()
  }
})
</script>

<template>
  <div class="app-root">
    <!-- 未登录界面 -->
    <div v-if="authChecked && !user" class="login-page">
      <div class="login-top-actions">
        <button class="btn btn-ghost btn-sm" @click="prefs.theme = prefs.theme === 'light' ? 'dark' : 'light'">
          {{ prefs.theme === 'light' ? t(prefs.lang, 'themeDark') : t(prefs.lang, 'themeLight') }}
        </button>
        <button class="btn btn-ghost btn-sm" @click="prefs.lang = prefs.lang === 'zh' ? 'en' : 'zh'">
          {{ prefs.lang === 'zh' ? 'EN' : '中文' }}
        </button>
        <button class="btn btn-secondary btn-sm" @click="showHashModal = true">
          {{ t(prefs.lang, 'hashTool') }}
        </button>
      </div>

      <form class="login-card" @submit.prevent="handleLogin">
        <h1>{{ t(prefs.lang, 'appTitle') }}</h1>
        <p class="muted">{{ t(prefs.lang, 'loginSubtitle') }}</p>
        <div class="field">
          <label>{{ t(prefs.lang, 'username') }}</label>
          <input v-model="loginForm.username" class="input" autocomplete="username" required />
        </div>
        <div class="field">
          <label>{{ t(prefs.lang, 'password') }}</label>
          <input
            v-model="loginForm.password"
            type="password"
            class="input"
            autocomplete="current-password"
            required
          />
        </div>
        <div v-if="loginError" class="error-text">{{ loginError }}</div>
        <button class="btn btn-primary btn-block" type="submit" :disabled="loginLoading">
          {{ loginLoading ? t(prefs.lang, 'loggingIn') : t(prefs.lang, 'login') }}
        </button>
      </form>
    </div>

    <!-- 主工作区 -->
    <div v-else-if="user" class="workspace">
      <header class="toolbar">
        <div class="toolbar-group">
          <strong class="brand">{{ t(prefs.lang, 'appTitle') }}</strong>
          <div class="segmented">
            <button
              class="seg-btn"
              :class="{ active: viewMode === 'map' }"
              @click="viewMode = 'map'"
            >
              {{ t(prefs.lang, 'viewMap') }}
            </button>
            <button
              class="seg-btn"
              :class="{ active: viewMode === 'table' }"
              @click="viewMode = 'table'"
            >
              {{ t(prefs.lang, 'viewTable') }}
            </button>
          </div>
        </div>

        <div class="toolbar-group toolbar-filters">
          <div class="segmented">
            <button
              class="seg-btn"
              :class="{ active: filterMode === 'day' }"
              @click="filterMode = 'day'"
            >
              {{ t(prefs.lang, 'filterDay') }}
            </button>
            <button
              class="seg-btn"
              :class="{ active: filterMode === 'month' }"
              @click="filterMode = 'month'"
            >
              {{ t(prefs.lang, 'filterMonth') }}
            </button>
            <button
              class="seg-btn"
              :class="{ active: filterMode === 'custom' }"
              @click="filterMode = 'custom'"
            >
              {{ t(prefs.lang, 'filterCustom') }}
            </button>
          </div>

          <div v-if="filterMode === 'day'" class="relative-wrap">
            <button class="btn btn-secondary btn-sm mono" @click="showCalendar = !showCalendar">
              {{ selectedDate }} ▾
            </button>
            <CalendarPopup
              v-if="showCalendar"
              :lang="prefs.lang"
              :selected-date="selectedDate"
              :include-anomaly="prefs.showAnomalies"
              @select="onCalendarSelect"
              @close="showCalendar = false"
            />
          </div>

          <input
            v-else-if="filterMode === 'month'"
            v-model="selectedMonth"
            type="month"
            class="input input-sm"
          />

          <div v-else class="custom-range">
            <input v-model="customStart" type="datetime-local" class="input input-sm" />
            <span>—</span>
            <input v-model="customEnd" type="datetime-local" class="input input-sm" />
            <button class="btn btn-primary btn-sm" @click="applyCustomRange">
              {{ t(prefs.lang, 'apply') }}
            </button>
          </div>

          <select v-if="viewMode === 'map'" v-model="prefs.mapType" class="select select-sm">
            <option v-for="mt in mapTypes" :key="mt.value" :value="mt.value">
              {{ t(prefs.lang, mt.labelKey) }}
            </option>
          </select>

          <label
            v-if="viewMode === 'map' && (prefs.mapType === 'satellite2d' || prefs.mapType === 'satellite3d')"
            class="toggle-chip"
          >
            <input v-model="prefs.showSatOverlay" type="checkbox" />
            <span>{{ t(prefs.lang, 'showSatOverlay') }}</span>
          </label>

          <label v-if="viewMode === 'map'" class="toggle-chip">
            <input v-model="prefs.showPoints" type="checkbox" />
            <span>{{ t(prefs.lang, 'showPoints') }}</span>
          </label>

          <label class="toggle-chip">
            <input v-model="prefs.showAnomalies" type="checkbox" />
            <span>{{ t(prefs.lang, 'showAnomalies') }}</span>
          </label>

          <select v-if="viewMode === 'table'" v-model="sortOrder" class="select select-sm">
            <option value="timestamp desc">{{ t(prefs.lang, 'sortDesc') }}</option>
            <option value="timestamp asc">{{ t(prefs.lang, 'sortAsc') }}</option>
          </select>
        </div>

        <div class="toolbar-group toolbar-actions">
          <button
            v-if="user.can_write"
            class="btn btn-primary btn-sm"
            @click="showImportModal = true"
          >
            {{ t(prefs.lang, 'importBtn') }}
          </button>

          <div class="relative-wrap">
            <button class="btn btn-secondary btn-sm" @click="showExportMenu = !showExportMenu">
              {{ t(prefs.lang, 'exportBtn') }} ▾
            </button>
            <div v-if="showExportMenu" class="dropdown-menu">
              <button class="dropdown-item" @click="triggerExport('gpx')">
                {{ t(prefs.lang, 'exportGpx') }}
              </button>
              <button class="dropdown-item" @click="triggerExport('geojson')">
                {{ t(prefs.lang, 'exportGeojson') }}
              </button>
            </div>
          </div>

          <button class="btn btn-ghost btn-sm" @click="showHashModal = true">
            {{ t(prefs.lang, 'hashTool') }}
          </button>
          <button
            class="btn btn-ghost btn-sm"
            @click="prefs.theme = prefs.theme === 'light' ? 'dark' : 'light'"
          >
            {{ prefs.theme === 'light' ? t(prefs.lang, 'themeDark') : t(prefs.lang, 'themeLight') }}
          </button>
          <button class="btn btn-ghost btn-sm" @click="prefs.lang = prefs.lang === 'zh' ? 'en' : 'zh'">
            {{ prefs.lang === 'zh' ? 'EN' : '中文' }}
          </button>

          <span class="user-pill">
            {{ user.username }}
            <small>{{ user.can_write ? t(prefs.lang, 'readWriteBadge') : t(prefs.lang, 'readOnlyBadge') }}</small>
          </span>
          <button class="btn btn-ghost btn-sm" @click="handleLogout">
            {{ t(prefs.lang, 'logout') }}
          </button>
        </div>
      </header>

      <main class="main-area" @click="showCalendar = false; showExportMenu = false">
        <MapView
          v-if="viewMode === 'map'"
          :lang="prefs.lang"
          :theme="prefs.theme"
          :map-type="prefs.mapType"
          :show-points="prefs.showPoints"
          :show-anomalies="prefs.showAnomalies"
          :show-sat-overlay="prefs.showSatOverlay"
          :points="mapPoints"
          :segments="mapSegments"
          :stats="mapStats"
          :initial-viewport="prefs.viewport"
          :fit-trigger="fitTrigger"
          :loading="mapLoading"
          @viewport-change="onViewportChange"
        />

        <TableView
          v-else
          :lang="prefs.lang"
          :list="tableList"
          :total="tableTotal"
          :page="tablePage"
          :page-size="tablePageSize"
          :loading="tableLoading"
          :can-write="user.can_write"
          :show-anomalies="prefs.showAnomalies"
          @page-change="(p) => { tablePage = p; loadTableData() }"
          @delete-ids="handleDeleteIds"
        />
      </main>
    </div>

    <PasswordHashModal v-if="showHashModal" :lang="prefs.lang" @close="showHashModal = false" />
    <ImportModal
      v-if="showImportModal"
      :lang="prefs.lang"
      @close="showImportModal = false"
      @imported="refreshCurrentView"
      @unauthorized="onImportUnauthorized"
    />

    <div v-if="toastMessage" class="toast">{{ toastMessage }}</div>
  </div>
</template>

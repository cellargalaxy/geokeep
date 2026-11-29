<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { t } from '../i18n'
import type { Lang, PointItem } from '../types'

const props = defineProps<{
  lang: Lang
  list: PointItem[]
  total: number
  page: number
  pageSize: number
  loading: boolean
  canWrite: boolean
  showAnomalies: boolean
}>()

const emit = defineEmits<{
  (e: 'page-change', page: number): void
  (e: 'delete-ids', ids: number[]): void
}>()

const selectedIds = ref<Set<number>>(new Set())

watch(
  () => props.list,
  () => {
    selectedIds.value = new Set()
  },
)

const totalPages = computed(() => Math.max(1, Math.ceil(props.total / props.pageSize)))
const allChecked = computed(
  () => props.list.length > 0 && props.list.every((item) => selectedIds.value.has(item.id)),
)

function toggleAll() {
  if (allChecked.value) {
    selectedIds.value = new Set()
  } else {
    selectedIds.value = new Set(props.list.map((item) => item.id))
  }
}

function toggleOne(id: number) {
  const next = new Set(selectedIds.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  selectedIds.value = next
}

function handleDelete() {
  if (selectedIds.value.size === 0) return
  if (!window.confirm(t(props.lang, 'deleteConfirm', { count: selectedIds.value.size }))) {
    return
  }
  emit('delete-ids', Array.from(selectedIds.value))
}

function formatTime(ts: number): string {
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

function formatNum(val: number | undefined, digits = 1): string {
  if (val === undefined || val === null || !Number.isFinite(val)) return '—'
  return val.toFixed(digits)
}
</script>

<template>
  <div class="table-container">
    <div v-if="canWrite && selectedIds.size > 0" class="table-bulk-bar">
      <button class="btn btn-danger btn-sm" @click="handleDelete">
        {{ t(lang, 'deleteSelected', { count: selectedIds.size }) }}
      </button>
    </div>

    <div class="table-scroll">
      <table class="data-table">
        <thead>
          <tr>
            <th v-if="canWrite" class="col-check">
              <input type="checkbox" :checked="allChecked" @change="toggleAll" />
            </th>
            <th>{{ t(lang, 'tableTime') }}</th>
            <th>{{ t(lang, 'tableCoord') }}</th>
            <th>{{ t(lang, 'tableSpeed') }}</th>
            <th>{{ t(lang, 'tableAltitude') }}</th>
            <th v-if="showAnomalies">{{ t(lang, 'tableStatus') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="loading">
            <td :colspan="canWrite ? (showAnomalies ? 6 : 5) : (showAnomalies ? 5 : 4)" class="empty-cell">
              {{ t(lang, 'loading') }}
            </td>
          </tr>
          <tr v-else-if="list.length === 0">
            <td :colspan="canWrite ? (showAnomalies ? 6 : 5) : (showAnomalies ? 5 : 4)" class="empty-cell">
              {{ t(lang, 'noData') }}
            </td>
          </tr>
          <tr v-for="item in list" :key="item.id" :class="{ 'row-anomaly': item.anomaly }">
            <td v-if="canWrite" class="col-check">
              <input
                type="checkbox"
                :checked="selectedIds.has(item.id)"
                @change="toggleOne(item.id)"
              />
            </td>
            <td class="mono">{{ formatTime(item.timestamp) }}</td>
            <td class="mono">{{ item.latitude.toFixed(6) }}, {{ item.longitude.toFixed(6) }}</td>
            <td class="mono">{{ formatNum(item.speed, 1) }}</td>
            <td class="mono">{{ formatNum(item.altitude, 1) }}</td>
            <td v-if="showAnomalies">
              <span class="badge" :class="item.anomaly ? 'badge-error' : 'badge-done'">
                {{ item.anomaly ? t(lang, 'statusAnomaly') : t(lang, 'statusNormal') }}
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="pagination-bar">
      <button
        class="btn btn-secondary btn-sm"
        :disabled="page <= 1 || loading"
        @click="emit('page-change', page - 1)"
      >
        {{ t(lang, 'prevPage') }}
      </button>
      <span class="muted small">
        {{ t(lang, 'pageInfo', { page, totalPages, total }) }}
      </span>
      <button
        class="btn btn-secondary btn-sm"
        :disabled="page >= totalPages || loading"
        @click="emit('page-change', page + 1)"
      >
        {{ t(lang, 'nextPage') }}
      </button>
    </div>
  </div>
</template>

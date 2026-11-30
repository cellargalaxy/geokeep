<script setup lang="ts">
import { ref } from 'vue'
import { ApiError, apiBatchInsert } from '../api'
import { t } from '../i18n'
import type { Lang } from '../types'
import { parseTrackFile } from '../utils/parsers'

const props = defineProps<{ lang: Lang }>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'imported'): void
  (e: 'unauthorized'): void
}>()

interface FileReport {
  name: string
  status: 'pending' | 'running' | 'done' | 'error'
  inserted: number
  skipped: number
  anomalies: number
  error?: string
}

const BATCH_SIZE = 2000
const selectedFiles = ref<File[]>([])
const reports = ref<FileReport[]>([])
const running = ref(false)
const progressPct = ref(0)
const totals = ref({ inserted: 0, skipped: 0, anomalies: 0 })

function onFilesChanged(event: Event) {
  const input = event.target as HTMLInputElement
  const files = input.files ? Array.from(input.files) : []
  selectedFiles.value = files
  reports.value = files.map((file) => ({
    name: file.name,
    status: 'pending',
    inserted: 0,
    skipped: 0,
    anomalies: 0,
  }))
  progressPct.value = 0
  totals.value = { inserted: 0, skipped: 0, anomalies: 0 }
}

async function startImport() {
  if (selectedFiles.value.length === 0 || running.value) return
  running.value = true
  totals.value = { inserted: 0, skipped: 0, anomalies: 0 }
  progressPct.value = 0
  for (const report of reports.value) {
    report.status = 'pending'
    report.inserted = 0
    report.skipped = 0
    report.anomalies = 0
    report.error = undefined
  }

  try {
    for (let i = 0; i < selectedFiles.value.length; i++) {
      const file = selectedFiles.value[i]
      const report = reports.value[i]
      report.status = 'running'
      report.error = undefined

      try {
        const parsed = await parseTrackFile(file)
        if (parsed.points.length === 0) {
          report.status = 'error'
          report.error = t(props.lang, 'importNoPoints')
          continue
        }
        // 分批上传前按时间升序排列，保证单批时间跨度紧凑，避免后端漂移校验拉取跨时段无关历史数据
        parsed.points.sort((a, b) => a.timestamp - b.timestamp)
        const totalBatches = Math.ceil(parsed.points.length / BATCH_SIZE)
        for (let b = 0; b < totalBatches; b++) {
          const chunk = parsed.points.slice(b * BATCH_SIZE, (b + 1) * BATCH_SIZE)
          const res = await apiBatchInsert(chunk)
          report.inserted += res.inserted
          report.skipped += res.skipped
          report.anomalies += res.anomalies
          totals.value.inserted += res.inserted
          totals.value.skipped += res.skipped
          totals.value.anomalies += res.anomalies

          const fileShare = (b + 1) / totalBatches
          progressPct.value = Math.round(((i + fileShare) / selectedFiles.value.length) * 100)
        }
        report.status = 'done'
      } catch (err) {
        report.status = 'error'
        report.error = err instanceof Error ? err.message : String(err)
        if (err instanceof ApiError && err.code === 401) {
          emit('unauthorized')
          return
        }
      }
    }
    progressPct.value = 100
    emit('imported')
  } finally {
    running.value = false
  }
}
</script>

<template>
  <div class="modal-backdrop" @click.self="!running && emit('close')">
    <div class="modal-card modal-lg">
      <div class="modal-header">
        <h3>{{ t(lang, 'importTitle') }}</h3>
        <button class="btn btn-ghost btn-sm" :disabled="running" @click="emit('close')">✕</button>
      </div>
      <p class="modal-desc">{{ t(lang, 'importDesc') }}</p>

      <div class="form-row">
        <label class="btn btn-secondary file-picker">
          {{ t(lang, 'selectFiles') }}
          <input
            type="file"
            multiple
            accept=".gpx,.geojson,.json,application/gpx+xml,application/geo+json,application/json"
            :disabled="running"
            @change="onFilesChanged"
          />
        </label>
        <button
          class="btn btn-primary"
          :disabled="selectedFiles.length === 0 || running"
          @click="startImport"
        >
          {{ running ? t(lang, 'importing') : t(lang, 'startImport') }}
        </button>
      </div>

      <div v-if="running || progressPct > 0" class="progress-wrap">
        <div class="progress-bar">
          <div class="progress-fill" :style="{ width: `${progressPct}%` }"></div>
        </div>
        <div class="progress-text">
          {{ progressPct }}% ·
          {{
            t(lang, 'importSummary', {
              inserted: totals.inserted,
              skipped: totals.skipped,
              anomalies: totals.anomalies,
            })
          }}
        </div>
      </div>

      <div v-if="reports.length > 0" class="import-list">
        <div v-for="item in reports" :key="item.name" class="import-item">
          <div class="import-item-head">
            <span class="import-name">{{ item.name }}</span>
            <span class="badge" :class="`badge-${item.status}`">{{ item.status }}</span>
          </div>
          <div v-if="item.status === 'done'" class="muted small">
            {{
              t(lang, 'importSummary', {
                inserted: item.inserted,
                skipped: item.skipped,
                anomalies: item.anomalies,
              })
            }}
          </div>
          <div v-if="item.error" class="error-text small">{{ item.error }}</div>
        </div>
      </div>

      <div class="modal-footer">
        <button class="btn btn-secondary" :disabled="running" @click="emit('close')">
          {{ t(lang, 'close') }}
        </button>
      </div>
    </div>
  </div>
</template>

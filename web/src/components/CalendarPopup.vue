<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { apiQueryCalendar } from '../api'
import { getWeekdays, t } from '../i18n'
import type { Lang } from '../types'

const props = defineProps<{
  lang: Lang
  selectedDate: string
  includeAnomaly: boolean
}>()

const emit = defineEmits<{
  (e: 'select', dateStr: string): void
  (e: 'close'): void
}>()

const initial = props.selectedDate ? new Date(`${props.selectedDate}T00:00:00`) : new Date()
const viewYear = ref(initial.getFullYear())
const viewMonth = ref(initial.getMonth() + 1)
const activeDates = ref<Set<string>>(new Set())
const loading = ref(false)
let calendarReqSeq = 0

async function loadActiveDates() {
  const seq = ++calendarReqSeq
  loading.value = true
  try {
    const tzOffsetMin = -new Date().getTimezoneOffset()
    const res = await apiQueryCalendar({
      year: viewYear.value,
      month: viewMonth.value,
      tz_offset_min: tzOffsetMin,
      include_anomaly: props.includeAnomaly,
    })
    if (seq !== calendarReqSeq) return
    activeDates.value = new Set(res.dates ?? [])
  } catch {
    if (seq !== calendarReqSeq) return
    activeDates.value = new Set()
  } finally {
    if (seq === calendarReqSeq) {
      loading.value = false
    }
  }
}

function shiftMonth(delta: number) {
  let m = viewMonth.value + delta
  let y = viewYear.value
  if (m < 1) {
    m = 12
    y -= 1
  } else if (m > 12) {
    m = 1
    y += 1
  }
  viewYear.value = y
  viewMonth.value = m
}

interface DayCell {
  label: number | null
  dateStr: string
  hasData: boolean
  isSelected: boolean
}

const cells = computed<DayCell[]>(() => {
  const firstDay = new Date(viewYear.value, viewMonth.value - 1, 1)
  const startOffset = (firstDay.getDay() + 6) % 7 // 周一为每周第一天
  const daysInMonth = new Date(viewYear.value, viewMonth.value, 0).getDate()
  const list: DayCell[] = []
  for (let i = 0; i < startOffset; i++) {
    list.push({ label: null, dateStr: '', hasData: false, isSelected: false })
  }
  const ym = `${viewYear.value}-${String(viewMonth.value).padStart(2, '0')}`
  for (let day = 1; day <= daysInMonth; day++) {
    const dateStr = `${ym}-${String(day).padStart(2, '0')}`
    list.push({
      label: day,
      dateStr,
      hasData: activeDates.value.has(dateStr),
      isSelected: dateStr === props.selectedDate,
    })
  }
  return list
})

watch([viewYear, viewMonth, () => props.includeAnomaly], () => {
  void loadActiveDates()
})

onMounted(() => {
  void loadActiveDates()
})
</script>

<template>
  <div class="calendar-popover">
    <div class="calendar-header">
      <button class="btn btn-ghost btn-sm" @click="shiftMonth(-1)">‹</button>
      <span class="calendar-month">
        {{ viewYear }}-{{ String(viewMonth).padStart(2, '0') }}
        <span v-if="loading" class="muted">·</span>
      </span>
      <button class="btn btn-ghost btn-sm" @click="shiftMonth(1)">›</button>
    </div>
    <div class="calendar-hint">{{ t(lang, 'calendarTitle') }}</div>
    <div class="calendar-grid calendar-weekdays">
      <div v-for="wd in getWeekdays(lang)" :key="wd" class="calendar-wd">{{ wd }}</div>
    </div>
    <div class="calendar-grid">
      <button
        v-for="(cell, idx) in cells"
        :key="idx"
        class="calendar-cell"
        :class="{
          empty: cell.label === null,
          active: cell.hasData,
          selected: cell.isSelected,
        }"
        :disabled="cell.label === null"
        @click="cell.dateStr && emit('select', cell.dateStr)"
      >
        {{ cell.label ?? '' }}
      </button>
    </div>
  </div>
</template>

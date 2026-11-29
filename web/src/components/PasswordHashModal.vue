<script setup lang="ts">
import { ref } from 'vue'
import { t } from '../i18n'
import type { Lang } from '../types'
import { hashPasswordOffline } from '../utils/password'

defineProps<{ lang: Lang }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const plaintext = ref('')
const resultHash = ref('')
const computing = ref(false)
const copied = ref(false)

async function generate() {
  if (!plaintext.value) return
  computing.value = true
  copied.value = false
  try {
    resultHash.value = await hashPasswordOffline(plaintext.value)
  } finally {
    computing.value = false
  }
}

async function copyResult() {
  if (!resultHash.value) return
  try {
    await navigator.clipboard.writeText(resultHash.value)
    copied.value = true
    setTimeout(() => {
      copied.value = false
    }, 2000)
  } catch {
    // 兼容非 HTTPS 剪贴板回退
    const input = document.createElement('textarea')
    input.value = resultHash.value
    document.body.appendChild(input)
    input.select()
    document.execCommand('copy')
    document.body.removeChild(input)
    copied.value = true
    setTimeout(() => {
      copied.value = false
    }, 2000)
  }
}
</script>

<template>
  <div class="modal-backdrop" @click.self="emit('close')">
    <div class="modal-card">
      <div class="modal-header">
        <h3>{{ t(lang, 'hashToolTitle') }}</h3>
        <button class="btn btn-ghost btn-sm" @click="emit('close')">✕</button>
      </div>
      <p class="modal-desc">{{ t(lang, 'hashToolDesc') }}</p>
      <div class="form-row">
        <input
          v-model="plaintext"
          type="password"
          class="input"
          :placeholder="t(lang, 'hashInputPlaceholder')"
          @keyup.enter="generate"
        />
        <button class="btn btn-primary" :disabled="!plaintext || computing" @click="generate">
          {{ computing ? t(lang, 'generating') : t(lang, 'generateHash') }}
        </button>
      </div>
      <div v-if="resultHash" class="hash-output">
        <code>{{ resultHash }}</code>
        <button class="btn btn-secondary btn-sm" @click="copyResult">
          {{ copied ? t(lang, 'copied') : t(lang, 'copyHash') }}
        </button>
      </div>
      <div class="modal-footer">
        <button class="btn btn-secondary" @click="emit('close')">{{ t(lang, 'close') }}</button>
      </div>
    </div>
  </div>
</template>

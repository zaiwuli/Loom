<script setup>
import { ref, watch, nextTick, onUnmounted } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import { pushOverlay, popOverlay } from '../utils/overlayStack'
import PluginIcon from './PluginIcon.vue'

const props = defineProps({
  open: Boolean,
  defaultCid: { type: String, default: '' },
  defaultName: { type: String, default: '' },
  offlineDateDir: { type: Boolean, default: true }
})

const emit = defineEmits(['close', 'submitted', 'open-picker', 'toast'])

const magnetText = ref('')
const targetCid = ref(props.defaultCid || '')
const targetName = ref(props.defaultName || '')
const userPickedDir = ref(false)
const submitting = ref(false)
const dropOver = ref(false)
const fileName = ref('')
const inlineError = ref('')
const textareaRef = ref(null)

let prevFocusedEl = null
let prevBodyOverflow = ''

watch(
  () => [props.defaultCid, props.defaultName],
  ([cid, name]) => {
    if (!userPickedDir.value) {
      targetCid.value = cid || ''
      targetName.value = name || ''
    }
  },
  { immediate: true }
)

const OVERLAY_ID = 'quick-import-drawer'

watch(
  () => props.open,
  async (v) => {
    if (v) {
      inlineError.value = ''
      prevFocusedEl = document.activeElement
      pushOverlay(OVERLAY_ID, () => emit('close'))
      await nextTick()
      textareaRef.value?.focus?.()
    } else {
      popOverlay(OVERLAY_ID)
      if (prevFocusedEl && typeof prevFocusedEl.focus === 'function') {
        prevFocusedEl.focus()
      }
      prevFocusedEl = null
    }
  }
)

onUnmounted(() => {
  popOverlay(OVERLAY_ID)
})

function pickTargetDir() {
  emit('open-picker', (f) => {
    userPickedDir.value = true
    targetCid.value = f.cid
    targetName.value = f.name
  })
}

async function handleFile(file) {
  if (!file) return
  inlineError.value = ''
  const lower = file.name.toLowerCase()
  fileName.value = file.name
  try {
    if (lower.endsWith('.torrent')) {
      const fd = new FormData()
      fd.append('file', file)
      const data = await api('/api/v1/tasks/torrent', { method: 'POST', body: fd, timeoutMs: 30000 })
      magnetText.value = magnetText.value.trim() ? `${magnetText.value.trim()}\n${data.magnet}` : data.magnet
      emit('toast', `种子已转为磁链: ${data.name || data.info_hash}`)
    } else {
      const txt = await file.text()
      magnetText.value = magnetText.value.trim() ? `${magnetText.value.trim()}\n${txt.trim()}` : txt.trim()
      emit('toast', `已载入文本文件: ${file.name}`)
    }
  } catch (e) {
    inlineError.value = e.message || '读取文件失败'
  }
}

function onFileChange(ev) {
  const f = ev.target.files?.[0]
  ev.target.value = ''
  if (f) handleFile(f)
}

function onDragLeave(ev) {
  if (!ev.currentTarget.contains(ev.relatedTarget)) dropOver.value = false
}

function onDrop(ev) {
  dropOver.value = false
  const f = ev.dataTransfer?.files?.[0]
  if (f) handleFile(f)
}

async function submit() {
  inlineError.value = ''
  if (!magnetText.value.trim() || submitting.value) return
  submitting.value = true
  try {
    const res = await api('/api/v1/tasks/magnet', {
      method: 'POST',
      body: { text: magnetText.value, target_cid: targetCid.value }
    })
    // Only clear input after verified server success
    magnetText.value = ''
    fileName.value = ''
    const dateSuffix = res.date_dir ? ` → ${res.date_dir}` : ''
    emit('toast', `已导入 ${res.created} 条${dateSuffix}（提交 115: ${res.submitted}，去重跳过: ${res.skipped}）`)
    emit('submitted', res)
    emit('close')
  } catch (e) {
    // Preserve entered links on failure so user does not lose input
    inlineError.value = e.message || '提交离线任务失败，请检查链接或 115 连接状态'
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div
    v-if="open"
    role="dialog"
    aria-modal="true"
    aria-labelledby="quick-import-title"
    class="fixed inset-0 z-40 bg-slate-950/45 backdrop-blur-[2px] flex justify-end items-end sm:items-stretch"
    @click.self="emit('close')"
  >
    <div
      class="loom-drawer w-full sm:w-[460px] max-w-full h-[88dvh] sm:h-full bg-surface rounded-t-xl sm:rounded-none sm:border-l border-subtle flex flex-col overflow-hidden"
      :class="dropOver ? 'ring-2 ring-inset ring-accent' : ''"
      @dragover.prevent="dropOver = true"
      @dragleave="onDragLeave"
      @drop.prevent="onDrop"
    >
      <!-- Header -->
      <div class="px-5 py-4 border-b border-subtle flex items-start justify-between gap-3 shrink-0">
        <div>
          <h2 id="quick-import-title" class="text-lg font-semibold text-ink">新建离线任务</h2>
          <p class="text-xs text-ink-muted mt-0.5">支持磁力链、电驴、HTTP 链接或直接拖入种子与文本文件</p>
        </div>
        <button
          type="button"
          aria-label="关闭新建离线抽屉"
          class="w-8 h-8 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink flex items-center justify-center shrink-0 transition-colors"
          @click="emit('close')"
        >
          <PluginIcon icon="x" class="w-4 h-4" />
        </button>
      </div>

      <!-- Body -->
      <div class="flex-1 overflow-y-auto loom-scroll p-5 space-y-4">
        <!-- Destination Picker -->
        <div class="rounded-lg border border-subtle bg-subtle/45 px-3.5 py-2.5 flex items-center justify-between gap-3">
          <div class="flex items-center gap-2 min-w-0">
            <PluginIcon icon="folder" class="w-4 h-4 text-amber-600 dark:text-amber-400 shrink-0" />
            <span class="text-xs text-ink-muted shrink-0">保存至</span>
            <span class="text-sm font-medium text-ink truncate">
              {{ displayCIDName(targetCid, targetName, '根目录（默认）') }}
            </span>
            <span
              v-if="offlineDateDir"
              class="shrink-0 px-1.5 py-0.5 rounded bg-accent/10 text-accent font-mono text-[11px] font-medium"
              title="将自动在所选目录下创建或复用 YYYY-MM-DD 日期子文件夹"
            >
              /YYYY-MM-DD
            </span>
          </div>
          <button
            type="button"
            class="text-xs font-semibold text-accent hover:underline shrink-0 whitespace-nowrap"
            @click="pickTargetDir"
          >
            更改目录
          </button>
        </div>

        <!-- Protocol Tags -->
        <div class="flex items-center gap-1.5 flex-wrap">
          <span
            v-for="tag in ['magnet://', 'ed2k://', 'http(s)://', '.torrent / .txt']"
            :key="tag"
            class="px-2 py-0.5 rounded-md bg-subtle border border-subtle text-xs font-mono text-ink-muted"
          >
            {{ tag }}
          </span>
        </div>

        <!-- Dropzone Textarea -->
        <div class="space-y-1.5">
          <label for="quick-import-links" class="block text-xs font-medium text-ink-secondary">
            离线下载链接（每行一条）
          </label>
          <div class="relative">
            <textarea
              id="quick-import-links"
              ref="textareaRef"
              v-model="magnetText"
              rows="10"
              :aria-invalid="!!inlineError"
              :aria-describedby="inlineError ? 'quick-import-error' : undefined"
              placeholder="magnet:?xt=urn:btih:...&#10;ed2k://|file|...&#10;https://..."
              class="w-full p-3.5 rounded-lg font-mono text-sm leading-relaxed bg-subtle/50 border border-dashed border-strong focus:bg-surface focus:border-solid focus:border-accent focus:outline-none text-ink placeholder:text-ink-muted/70 resize-y transition-colors"
            />
            <div
              v-if="dropOver"
              class="pointer-events-none absolute inset-0 rounded-lg bg-accent/10 border-2 border-accent flex items-center justify-center"
            >
              <span class="px-3 py-1.5 rounded-lg bg-surface border border-accent/40 text-xs font-semibold text-accent">
                松开解析 .torrent / .txt 文件
              </span>
            </div>
          </div>
          <p class="text-xs text-ink-muted">也可直接将本地 .torrent 或 .txt 链接清单拖入此抽屉自动解析。</p>
        </div>

        <!-- Uploaded File Tag -->
        <div v-if="fileName" class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md bg-accent/10 text-accent text-xs font-medium">
          <PluginIcon icon="file" class="w-3.5 h-3.5 shrink-0" />
          <span class="truncate max-w-[260px]">{{ fileName }}</span>
          <button type="button" aria-label="清除文件名标记" class="hover:text-red-600" @click="fileName = ''">
            <PluginIcon icon="x" class="w-3 h-3" />
          </button>
        </div>

        <!-- Persistent Inline Error Banner -->
        <div
          v-if="inlineError"
          id="quick-import-error"
          role="alert"
          class="rounded-lg border border-red-500/30 bg-red-500/10 px-3.5 py-2.5 text-xs text-red-700 dark:text-red-300 flex items-start gap-2"
        >
          <PluginIcon icon="alert" class="w-4 h-4 shrink-0 mt-0.5" />
          <span class="leading-relaxed">{{ inlineError }}</span>
        </div>
      </div>

      <!-- Footer -->
      <div class="px-5 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))] sm:pb-3.5 border-t border-subtle bg-subtle/35 flex items-center justify-between gap-2 shrink-0">
        <label class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary hover:text-ink inline-flex items-center gap-1.5 cursor-pointer whitespace-nowrap transition-colors">
          <PluginIcon icon="upload" class="w-3.5 h-3.5" />
          <span>上传种子 / 文本</span>
          <input type="file" accept=".torrent,.txt" class="hidden" @change="onFileChange" />
        </label>
        <div class="flex items-center gap-2">
          <button
            type="button"
            class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary whitespace-nowrap transition-colors"
            @click="emit('close')"
          >
            取消
          </button>
          <button
            type="button"
            :disabled="submitting || !magnetText.trim()"
            class="h-8 px-4 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-45"
            @click="submit"
          >
            {{ submitting ? '提交中...' : '提交离线任务' }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup>
import { ref, computed } from 'vue'
import PluginIcon from './PluginIcon.vue'

const props = defineProps({
  logs: { type: Array, required: true },
  initialLoading: { type: Boolean, default: false },
  sseStatus: { type: String, default: 'connecting' }
})

const emit = defineEmits(['refresh', 'clear'])

const logLevelFilter = ref('all') // all | archive | bark | extract_offline | warn_err
const logQuery = ref('')

const LOG_TOPIC_LABELS = {
  bark: 'Bark 联动',
  archive: '目录整理',
  workbench: '目录整理',
  folding: '日期折叠',
  extract: '解压任务',
  local: '本地解压',
  offline: '离线任务',
  tasks: '任务调度',
  p115: '115 网盘',
  settings: '系统设置',
  plugins: '插件配置'
}

function logTopicLabel(topic) {
  return LOG_TOPIC_LABELS[String(topic || '').toLowerCase()] || topic || '系统事件'
}

function formatTimeShort(ts) {
  if (!ts) return '--'
  const d = new Date(ts * 1000)
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

const filteredLogs = computed(() => {
  const q = logQuery.value.trim().toLowerCase()
  const f = logLevelFilter.value
  return props.logs.filter((l) => {
    const topic = String(l.topic || '').toLowerCase()
    if (f === 'warn_err' && l.level !== 'error' && l.level !== 'warn') return false
    if (f === 'archive' && !['archive', 'workbench', 'folding'].includes(topic)) return false
    if (f === 'bark' && topic !== 'bark') return false
    if (f === 'extract_offline' && !['extract', 'local', 'offline', 'tasks', 'p115'].includes(topic)) return false
    if (!q) return true
    return (l.message || '').toLowerCase().includes(q) || topic.includes(q)
  })
})
</script>

<template>
  <div class="space-y-4">
    <section class="loom-panel rounded-xl overflow-hidden">
      <!-- Filter & Action Toolbar -->
      <div class="px-4 py-3 border-b border-subtle flex items-center justify-between gap-2.5 flex-wrap">
        <div class="inline-flex max-w-full overflow-x-auto p-0.5 rounded-lg bg-subtle border border-subtle text-xs">
          <button
            v-for="lf in [
              { k: 'all', l: '全部事件' },
              { k: 'archive', l: '整理与归档' },
              { k: 'extract_offline', l: '解压与离线' },
              { k: 'bark', l: 'Bark 联动' },
              { k: 'warn_err', l: '告警与错误' }
            ]"
            :key="lf.k"
            type="button"
            class="shrink-0 h-7 px-2.5 rounded-md font-medium whitespace-nowrap transition-colors"
            :class="logLevelFilter === lf.k ? 'bg-surface text-accent font-semibold shadow-sm' : 'text-ink-secondary hover:text-ink'"
            @click="logLevelFilter = lf.k"
          >
            {{ lf.l }}
          </button>
        </div>

        <div class="flex items-center gap-2 w-full sm:w-auto">
          <div class="relative flex-1 sm:w-56">
            <PluginIcon icon="search" class="w-3.5 h-3.5 text-ink-muted absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              v-model="logQuery"
              placeholder="筛选日志关键词..."
              class="w-full h-8 pl-8 pr-3 rounded-lg text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:border-accent focus:outline-none transition-colors"
            />
          </div>
          <button
            type="button"
            class="shrink-0 h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary hover:text-red-600 whitespace-nowrap transition-colors"
            @click="emit('clear')"
          >
            清空列表
          </button>
          <button
            type="button"
            title="刷新运行日志"
            aria-label="刷新运行日志"
            class="shrink-0 w-8 h-8 rounded-lg border border-subtle bg-surface hover:border-strong text-ink-secondary hover:text-ink flex items-center justify-center transition-colors"
            @click="emit('refresh')"
          >
            <PluginIcon icon="refresh" class="w-3.5 h-3.5" />
          </button>
        </div>
      </div>

      <!-- Desktop Column Header -->
      <div class="hidden md:grid md:grid-cols-[110px_112px_104px_minmax(0,1fr)_76px] md:items-center md:gap-4 px-4 h-9 border-b border-subtle bg-subtle/50 text-xs font-medium text-ink-muted">
        <span>时间</span>
        <span>事件类型</span>
        <span>模块</span>
        <span>详细说明</span>
        <span class="text-right">级别</span>
      </div>

      <!-- Loading Skeleton -->
      <div v-if="initialLoading && !logs.length" class="divide-y divide-[var(--border-subtle)]">
        <div v-for="i in 5" :key="i" class="px-4 py-3 flex items-center gap-4 animate-pulse">
          <div class="h-3.5 bg-subtle rounded w-20" />
          <div class="h-5 bg-subtle rounded-md w-20" />
          <div class="h-3.5 bg-subtle rounded flex-1" />
        </div>
      </div>

      <!-- Empty -->
      <div v-else-if="!filteredLogs.length" class="py-16 text-center space-y-2">
        <div class="w-10 h-10 mx-auto rounded-lg bg-subtle border border-subtle flex items-center justify-center text-ink-muted">
          <PluginIcon icon="logs" class="w-5 h-5" />
        </div>
        <div class="text-sm font-semibold text-ink">暂无匹配日志</div>
        <div class="text-xs text-ink-muted">
          实时事件流: {{ sseStatus === 'connected' ? '已连接' : '重连中' }}
        </div>
      </div>

      <!-- Rows -->
      <div v-else class="divide-y divide-[var(--border-subtle)] max-h-[calc(100dvh-14.5rem)] overflow-y-auto loom-scroll">
        <div
          v-for="l in filteredLogs"
          :key="l.id"
          class="px-4 py-2.5 flex flex-col gap-1 md:grid md:grid-cols-[110px_112px_104px_minmax(0,1fr)_76px] md:items-center md:gap-4 hover:bg-subtle/40 transition-colors text-xs"
        >
          <span class="font-mono num-tabular text-ink-muted whitespace-nowrap">
            {{ formatTimeShort(l.created_at) }}
          </span>
          <div>
            <span class="inline-flex items-center px-2 py-0.5 rounded-md text-xs font-medium bg-subtle border border-subtle text-ink-secondary whitespace-nowrap">
              {{ logTopicLabel(l.topic) }}
            </span>
          </div>
          <span class="font-mono text-ink-muted truncate">{{ l.topic || 'system' }}</span>
          <span class="text-ink break-words leading-relaxed min-w-0">{{ l.message }}</span>
          <div class="md:text-right">
            <span
              class="inline-flex items-center px-2 py-0.5 rounded-full text-xs font-medium whitespace-nowrap"
              :class="
                l.level === 'error'
                  ? 'bg-red-500/10 text-red-700 dark:text-red-300'
                  : l.level === 'warn'
                    ? 'bg-amber-500/10 text-amber-700 dark:text-amber-300'
                    : 'bg-subtle text-ink-muted'
              "
            >
              {{ l.level === 'error' ? '错误' : l.level === 'warn' ? '告警' : '正常' }}
            </span>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<script setup>
import { ref, computed, watch } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import { getPluginComponent } from '../plugins/registry'
import PathCenterView from './PathCenterView.vue'
import PluginFormsExtra from './PluginFormsExtra.vue'
import PluginIcon from './PluginIcon.vue'
import ToggleSwitch from './ToggleSwitch.vue'

const props = defineProps({
  plugins: { type: Array, required: true },
  pluginStatuses: { type: Object, default: () => ({}) },
  activePluginId: { type: String, default: '' },
  health: { type: Object, required: true },
  rules: { type: Object, default: null },
  p115Form: { type: Object, required: true },
  ocrForm: { type: Object, required: true },
  ocrPingStatus: { type: String, default: '' },
  unpackForm: { type: Object, required: true },
  passwordLines: { type: String, default: '' },
  stripPrefixLines: { type: String, default: '' },
  gitPlanCfg: { type: Object, required: true },
  initDirsBusy: { type: Boolean, default: false },
  outputIdxStats: { type: Object, default: () => ({ indexed_count: 0, updated_at: 0 }) },
  outputIdxSyncing: { type: Boolean, default: false },
  cacheStatus: { type: Object, default: () => ({ sevenzip_available: false, cache_mb: '0.0', cache_files: 0 }) },
  cacheClearing: { type: Boolean, default: false }
})

const emit = defineEmits([
  'select-plugin',
  'open-picker',
  'toast',
  'save-p115',
  'save-ocr',
  'ping-ocr',
  'save-unpack',
  'save-rules',
  'save-rules-payload',
  'save-git',
  'init-dirs',
  'sync-index',
  'clear-cache',
  'paths-saved',
  'reload-all',
  'jump-workbench',
  'update:passwordLines',
  'update:stripPrefixLines'
])

const CATEGORY_LABELS = {
  storage: '存储与连接',
  ingest: '采集与监控',
  extract: '压缩与解压',
  archive: '整理与归档',
  notify: '通知与接入'
}

const CATEGORY_MODE_LABELS = {
  junk: '广告垃圾清理',
  quarantine: '旧资源隔离',
  keyword_sub: '关键词 / 子分类',
  archive: '压缩包分类',
  date_tree: '按年月分目录',
  fallback: '兜底归档'
}

const PLUGIN_STATUS_STYLES = {
  active: { pill: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 ring-emerald-500/30 font-semibold', dot: 'bg-emerald-500' },
  idle: { pill: 'bg-accent/12 text-accent ring-accent/25 font-medium', dot: 'bg-accent' },
  warn: { pill: 'bg-amber-500/15 text-amber-700 dark:text-amber-300 ring-amber-500/30 font-semibold', dot: 'bg-amber-500' },
  off: { pill: 'bg-slate-500/10 text-ink-muted ring-slate-500/20 font-medium', dot: 'bg-slate-400' }
}

const pluginFilter = ref('all')
const pluginQuery = ref('')
const pathCenterRef = ref(null)
const extraFormRef = ref(null)
const customPluginRef = ref(null)

// Categories / naming / regex local editing state
const selectedCatId = ref('')
const namingBatchMode = ref(false)
const newNamingWord = ref('')
const previewInput = ref('')
const previewOutput = ref('')

const allReadyPlugins = computed(() => props.plugins.filter((p) => p.ready))

function pluginCategoryCount(cat) {
  if (cat === 'all') return allReadyPlugins.value.length
  return allReadyPlugins.value.filter((p) => p.category === cat).length
}

const readyPlugins = computed(() => {
  const q = pluginQuery.value.trim().toLowerCase()
  return allReadyPlugins.value.filter((p) => {
    if (pluginFilter.value !== 'all' && p.category !== pluginFilter.value) return false
    if (!q) return true
    return p.name.toLowerCase().includes(q) || p.desc.toLowerCase().includes(q)
  })
})

const corePlugins = computed(() => allReadyPlugins.value.filter((p) => p.core))

const groupedExtraPlugins = computed(() => {
  const order = ['storage', 'ingest', 'extract', 'archive', 'notify']
  return order
    .map((cat) => ({
      cat,
      label: CATEGORY_LABELS[cat],
      items: allReadyPlugins.value.filter((p) => !p.core && p.category === cat)
    }))
    .filter((g) => g.items.length > 0)
})

const showGroupedPlugins = computed(() => pluginFilter.value === 'all' && !pluginQuery.value.trim())

const effectivePlugin = computed(() => {
  if (!props.activePluginId) return null
  return allReadyPlugins.value.find((p) => p.id === props.activePluginId) || null
})

function getPluginStatus(pl) {
  const id = pl?.id || ''
  if (id === 'cloud115') {
    if (props.health.cookie_decrypt_error) return { state: 'warn', label: 'Cookie 解密失败' }
    return props.health.p115_connected ? { state: 'active', label: '115 已连接' } : { state: 'warn', label: '未连接' }
  }
  if (id === 'storage') {
    return props.rules?.default_output_root_cid ? { state: 'active', label: '已设分类库' } : { state: 'idle', label: '待选分类库' }
  }
  if (id === 'unpack') {
    return props.unpackForm.output_date_dir ? { state: 'active', label: '按日期输出' } : { state: 'idle', label: '直接输出' }
  }
  if (id === 'passwords') {
    const n = (props.unpackForm.passwords || []).length
    return n > 0 ? { state: 'active', label: `${n} 条密码` } : { state: 'off', label: '暂无密码' }
  }
  if (id === 'ocr') {
    return props.ocrForm.enabled ? { state: 'active', label: '已启用' } : { state: 'off', label: '未启用' }
  }
  if (id === 'categories') {
    const n = (props.rules?.categories || []).filter((c) => c.enabled).length
    return { state: 'active', label: `已启 ${n} 条` }
  }
  if (id === 'naming') {
    const n = (props.rules?.strip_prefixes || []).length
    return { state: 'active', label: `${n} 个词条` }
  }
  if (id === 'regex_rules') {
    const n = (props.rules?.clean_options?.regex_rules || []).filter((r) => r.enabled).length
    return { state: 'active', label: `${n} 条启用` }
  }
  if (id === 'year_rules') {
    return { state: 'idle', label: `早于 ${props.rules?.delete_before_year || 2020}` }
  }
  if (id === 'junk') {
    return { state: 'active', label: `<${props.rules?.small_video_mb ?? 100}MB` }
  }
  if (id === 'ai') {
    return props.gitPlanCfg.repo ? { state: 'active', label: props.gitPlanCfg.repo.split('/').pop() } : { state: 'idle', label: 'LOOM1 就绪' }
  }
  if (id === 'media_exts') {
    const me = props.rules?.media_extensions || {}
    const cnt = (me.video?.length || 0) + (me.image?.length || 0) + (me.archive?.length || 0)
    return cnt > 0 ? { state: 'active', label: `${cnt} 种格式` } : { state: 'idle', label: '默认白名单' }
  }
  if (props.pluginStatuses[id]) return props.pluginStatuses[id]
  return { state: 'idle', label: '已就绪' }
}

const pwdLineModel = computed({
  get: () => props.passwordLines,
  set: (v) => emit('update:passwordLines', v)
})
const stripPrefixModel = computed({
  get: () => props.stripPrefixLines,
  set: (v) => emit('update:stripPrefixLines', v)
})

const namingWordsList = computed(() =>
  stripPrefixModel.value.split(/\r?\n/).map((x) => x.trim()).filter(Boolean)
)

const sortedCategories = computed(() => {
  const list = props.rules?.categories || []
  return [...list].sort((a, b) => (Number(a.priority) || 50) - (Number(b.priority) || 50))
})

const selectedCategory = computed(() => {
  const list = sortedCategories.value
  if (!list.length) return null
  return list.find((c) => c.id === selectedCatId.value) || list[0]
})

function addNamingWords() {
  const incoming = newNamingWord.value.split(/[,，\n]+/).map((s) => s.trim()).filter(Boolean)
  if (!incoming.length) return
  const cur = [...namingWordsList.value]
  for (const w of incoming) {
    if (!cur.includes(w)) cur.push(w)
  }
  stripPrefixModel.value = cur.join('\n')
  newNamingWord.value = ''
}

function removeNamingWord(idx) {
  const cur = [...namingWordsList.value]
  cur.splice(idx, 1)
  stripPrefixModel.value = cur.join('\n')
}

function categoryModeLabel(mode) {
  return CATEGORY_MODE_LABELS[mode] || mode || '关键词 / 子分类'
}

function isSystemFixedCategory(c) {
  return !!c?.builtin && ['junk', 'quarantine', 'fallback'].includes(c.mode)
}

function parseTagList(text) {
  return String(text || '').split(/[,，\n]+/).map((s) => s.trim()).filter(Boolean)
}

function joinTagList(list) {
  return Array.isArray(list) ? list.join(', ') : ''
}

function addCategory() {
  if (!props.rules) return
  if (!Array.isArray(props.rules.categories)) props.rules.categories = []
  const id = `cat_custom_${Date.now()}`
  const customCount = props.rules.categories.filter((c) => !c.builtin).length + 1
  const name = `自定义分类 ${customCount}`
  props.rules.categories.push({
    id,
    name,
    target_path: name,
    mode: 'keyword_sub',
    default_action: 'file_move',
    keywords: [],
    extensions: [],
    sub_rules: [],
    priority: 35,
    enabled: true,
    builtin: false
  })
  selectedCatId.value = id
}

function removeCategory(idOrIdx) {
  if (!props.rules?.categories) return
  const idx = typeof idOrIdx === 'string' ? props.rules.categories.findIndex((c) => c.id === idOrIdx) : idOrIdx
  if (idx < 0) return
  const target = props.rules.categories[idx]
  if (target?.builtin) return
  props.rules.categories.splice(idx, 1)
  if (selectedCatId.value === target?.id) selectedCatId.value = ''
}

function addCategorySubRule(c) {
  if (!Array.isArray(c.sub_rules)) c.sub_rules = []
  c.sub_rules.push({ folder: '', keywords: [] })
}

function removeCategorySubRule(c, subIdx) {
  if (!Array.isArray(c.sub_rules)) return
  c.sub_rules.splice(subIdx, 1)
}

function addRegexRule() {
  if (!props.rules) return
  if (!props.rules.clean_options) props.rules.clean_options = { regex_rules: [] }
  if (!Array.isArray(props.rules.clean_options.regex_rules)) props.rules.clean_options.regex_rules = []
  props.rules.clean_options.regex_rules.push({
    id: `rx_${Date.now()}`,
    name: '自定义正则',
    mode: 'strip',
    pattern: '',
    enabled: true
  })
}

const regexTrace = computed(() => {
  const sample = previewInput.value || ''
  const list = props.rules?.clean_options?.regex_rules || []
  let cur = sample
  return list
    .filter((r) => r.enabled && (r.pattern || '').trim())
    .map((r) => {
      try {
        const pyClean = r.pattern.replace(/^\(\?[imsx]+\)/, '')
        const flags = /^\(\?i\)/.test(r.pattern) ? 'gi' : 'g'
        const re = new RegExp(pyClean, flags)
        if ((r.mode || 'strip') === 'strip') {
          const next = cur.replace(re, '')
          const matched = sample !== '' && next !== cur
          cur = next
          return { name: r.name || '未命名正则', matched, error: false }
        }
        const stem = cur.replace(/\.[^.]+$/, '')
        return { name: r.name || '未命名正则', matched: sample !== '' && re.test(stem), error: false }
      } catch {
        return { name: r.name || '未命名正则', matched: false, error: true }
      }
    })
})

async function runRulePreview() {
  if (!previewInput.value.trim()) {
    previewOutput.value = ''
    return
  }
  try {
    const res = await api('/api/v1/rules/preview', {
      method: 'POST',
      body: { name: previewInput.value, rules: props.rules }
    })
    previewOutput.value = res.cleaned ?? ''
  } catch (e) {
    emit('toast', '预览失败: ' + e.message)
  }
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text)
    emit('toast', '已复制命令')
  } catch {
    emit('toast', '复制失败，请手动选中复制')
  }
}

function handleSaveActive() {
  const id = effectivePlugin.value?.id
  if (!id) return
  if (id === 'cloud115') emit('save-p115')
  else if (id === 'ocr') emit('save-ocr')
  else if (id === 'unpack' || id === 'passwords') emit('save-unpack')
  else if (id === 'storage') pathCenterRef.value?.save?.()
  else if (id === 'categories' || id === 'naming' || id === 'regex_rules') emit('save-rules', id)
  else if (getPluginComponent(id)) customPluginRef.value?.save?.()
  else if (id !== 'api') extraFormRef.value?.save?.()
}

const activeSaving = computed(() => {
  const id = effectivePlugin.value?.id
  if (id === 'storage') return !!pathCenterRef.value?.saving
  if (getPluginComponent(id)) return !!customPluginRef.value?.saving
  return !!extraFormRef.value?.saving
})

function refreshPathCenter() {
  pathCenterRef.value?.refresh?.()
}

watch(
  () => props.activePluginId,
  () => {
    previewOutput.value = ''
  }
)

defineExpose({ refreshPathCenter })
</script>

<template>
  <!-- 1. Plugin Hub Card Grid (when no plugin is opened) -->
  <div v-if="!effectivePlugin" class="space-y-5">
    <!-- Category Filter Pills -->
    <div class="flex items-center gap-2 flex-wrap">
      <button
        v-for="f in [
          { k: 'all', l: `全部插件 (${pluginCategoryCount('all')})` },
          { k: 'storage', l: `存储与连接 (${pluginCategoryCount('storage')})` },
          { k: 'ingest', l: `采集与监控 (${pluginCategoryCount('ingest')})` },
          { k: 'extract', l: `压缩与解压 (${pluginCategoryCount('extract')})` },
          { k: 'archive', l: `整理与归档 (${pluginCategoryCount('archive')})` },
          { k: 'notify', l: `通知与接入 (${pluginCategoryCount('notify')})` }
        ]"
        :key="f.k"
        type="button"
        class="shrink-0 h-9 px-3.5 sm:px-4 rounded-full text-xs font-medium border whitespace-nowrap transition"
        :class="
          pluginFilter === f.k
            ? 'bg-accent border-accent text-accent-fg shadow-sm font-semibold'
            : 'bg-surface border-subtle text-ink-secondary hover:border-strong hover:text-ink'
        "
        @click="pluginFilter = f.k"
      >
        {{ f.l }}
      </button>
    </div>

    <!-- Search Bar -->
    <div class="relative">
      <PluginIcon icon="search" class="w-4 h-4 text-ink-muted absolute left-3.5 top-1/2 -translate-y-1/2 pointer-events-none" />
      <input
        v-model="pluginQuery"
        placeholder="搜索插件名称或功能..."
        class="w-full h-11 pl-10 pr-4 rounded-2xl text-sm bg-surface border border-subtle focus:outline-none focus:border-accent focus:ring-2 focus:ring-accent/15"
      />
    </div>

    <!-- Grouped View (Core + Categories) -->
    <template v-if="showGroupedPlugins">
      <section v-if="corePlugins.length" class="space-y-3">
        <div class="flex items-center gap-2">
          <h2 class="text-base font-bold text-ink">常用必配</h2>
          <span class="px-2 py-0.5 rounded-full text-xs font-mono num-tabular bg-subtle text-ink-muted">{{ corePlugins.length }}</span>
        </div>
        <div class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          <button
            v-for="p in corePlugins"
            :key="p.id"
            type="button"
            class="group loom-card loom-card-hover text-left rounded-2xl p-4 flex flex-col justify-between gap-3.5 transition-all duration-150 hover:border-accent/40 active:scale-[0.99]"
            @click="emit('select-plugin', p)"
          >
            <div class="flex items-start gap-3.5">
              <PluginIcon :icon="p.icon" :color="p.color" size="md" />
              <div class="min-w-0 flex-1">
                <div class="flex items-center justify-between gap-2">
                  <h3 class="font-bold text-[15px] text-ink truncate group-hover:text-accent transition-colors">{{ p.name }}</h3>
                  <span
                    class="shrink-0 inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs ring-1 ring-inset whitespace-nowrap"
                    :class="(PLUGIN_STATUS_STYLES[getPluginStatus(p).state] || PLUGIN_STATUS_STYLES.off).pill"
                  >
                    <span class="w-1.5 h-1.5 rounded-full" :class="(PLUGIN_STATUS_STYLES[getPluginStatus(p).state] || PLUGIN_STATUS_STYLES.off).dot" />
                    {{ getPluginStatus(p).label }}
                  </span>
                </div>
                <p class="text-xs text-ink-secondary line-clamp-2 mt-1 leading-relaxed">{{ p.desc }}</p>
              </div>
            </div>
            <div class="pt-2.5 border-t border-subtle flex items-center justify-between gap-2 text-xs">
              <span class="text-ink-muted truncate">{{ CATEGORY_LABELS[p.category] || p.category }}</span>
              <span class="text-accent font-semibold inline-flex items-center gap-1 shrink-0 group-hover:translate-x-0.5 transition-transform">配置 →</span>
            </div>
          </button>
        </div>
      </section>

      <section v-for="grp in groupedExtraPlugins" :key="grp.cat" class="space-y-3 pt-1">
        <div class="flex items-center gap-2">
          <h2 class="text-base font-bold text-ink">{{ grp.label }}</h2>
          <span class="px-2 py-0.5 rounded-full text-xs font-mono num-tabular bg-subtle text-ink-muted">{{ grp.items.length }}</span>
        </div>
        <div class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          <button
            v-for="p in grp.items"
            :key="p.id"
            type="button"
            class="group loom-card loom-card-hover text-left rounded-2xl p-4 flex flex-col justify-between gap-3.5 transition-all duration-150 hover:border-accent/40 active:scale-[0.99]"
            @click="emit('select-plugin', p)"
          >
            <div class="flex items-start gap-3.5">
              <PluginIcon :icon="p.icon" :color="p.color" size="md" />
              <div class="min-w-0 flex-1">
                <div class="flex items-center justify-between gap-2">
                  <h3 class="font-bold text-[15px] text-ink truncate group-hover:text-accent transition-colors">{{ p.name }}</h3>
                  <span
                    class="shrink-0 inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs ring-1 ring-inset whitespace-nowrap"
                    :class="(PLUGIN_STATUS_STYLES[getPluginStatus(p).state] || PLUGIN_STATUS_STYLES.off).pill"
                  >
                    <span class="w-1.5 h-1.5 rounded-full" :class="(PLUGIN_STATUS_STYLES[getPluginStatus(p).state] || PLUGIN_STATUS_STYLES.off).dot" />
                    {{ getPluginStatus(p).label }}
                  </span>
                </div>
                <p class="text-xs text-ink-secondary line-clamp-2 mt-1 leading-relaxed">{{ p.desc }}</p>
              </div>
            </div>
            <div class="pt-2.5 border-t border-subtle flex items-center justify-between gap-2 text-xs">
              <span class="text-ink-muted truncate">{{ grp.label }}</span>
              <span class="text-accent font-semibold inline-flex items-center gap-1 shrink-0 group-hover:translate-x-0.5 transition-transform">配置 →</span>
            </div>
          </button>
        </div>
      </section>
    </template>

    <!-- Filtered Flat Grid -->
    <div v-else-if="!readyPlugins.length" class="loom-card rounded-2xl py-14 text-center text-sm text-ink-muted">
      暂无匹配的插件
    </div>
    <div v-else class="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
      <button
        v-for="p in readyPlugins"
        :key="p.id"
        type="button"
        class="group loom-card loom-card-hover text-left rounded-2xl p-4 flex flex-col justify-between gap-3.5 transition-all duration-150 hover:border-accent/40 active:scale-[0.99]"
        @click="emit('select-plugin', p)"
      >
        <div class="flex items-start gap-3.5">
          <PluginIcon :icon="p.icon" :color="p.color" size="md" />
          <div class="min-w-0 flex-1">
            <div class="flex items-center justify-between gap-2">
              <h3 class="font-bold text-[15px] text-ink truncate group-hover:text-accent transition-colors">{{ p.name }}</h3>
              <span
                class="shrink-0 inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs ring-1 ring-inset whitespace-nowrap"
                :class="(PLUGIN_STATUS_STYLES[getPluginStatus(p).state] || PLUGIN_STATUS_STYLES.off).pill"
              >
                <span class="w-1.5 h-1.5 rounded-full" :class="(PLUGIN_STATUS_STYLES[getPluginStatus(p).state] || PLUGIN_STATUS_STYLES.off).dot" />
                {{ getPluginStatus(p).label }}
              </span>
            </div>
            <p class="text-xs text-ink-secondary line-clamp-2 mt-1 leading-relaxed">{{ p.desc }}</p>
          </div>
        </div>
        <div class="pt-2.5 border-t border-subtle flex items-center justify-between gap-2 text-xs">
          <span class="text-ink-muted truncate">{{ CATEGORY_LABELS[p.category] || p.category }}</span>
          <span class="text-accent font-semibold inline-flex items-center gap-1 shrink-0 group-hover:translate-x-0.5 transition-transform">配置 →</span>
        </div>
      </button>
    </div>
  </div>

  <!-- 2. Plugin Detail Configuration View -->
  <section v-else class="min-w-0 space-y-4">
    <!-- Detail Header -->
    <div class="loom-panel rounded-2xl px-5 py-4 flex items-start sm:items-center justify-between gap-4 flex-wrap">
      <div class="flex items-center gap-3.5 min-w-0">
        <PluginIcon :icon="effectivePlugin.icon" :color="effectivePlugin.color" size="lg" />
        <div class="min-w-0">
          <div class="flex items-center gap-2 flex-wrap">
            <h2 class="text-lg font-bold text-ink tracking-tight">{{ effectivePlugin.name }}</h2>
            <span
              class="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs ring-1 ring-inset whitespace-nowrap"
              :class="(PLUGIN_STATUS_STYLES[getPluginStatus(effectivePlugin).state] || PLUGIN_STATUS_STYLES.off).pill"
            >
              <span class="w-1.5 h-1.5 rounded-full" :class="(PLUGIN_STATUS_STYLES[getPluginStatus(effectivePlugin).state] || PLUGIN_STATUS_STYLES.off).dot" />
              {{ getPluginStatus(effectivePlugin).label }}
            </span>
          </div>
          <p class="text-xs text-ink-secondary mt-1">{{ effectivePlugin.desc }}</p>
        </div>
      </div>

      <div class="flex items-center gap-2 shrink-0">
        <button
          type="button"
          class="h-9 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold text-ink-secondary hover:text-ink inline-flex items-center gap-1.5 transition-colors"
          @click="emit('select-plugin', null)"
        >
          <PluginIcon icon="arrowLeft" class="w-3.5 h-3.5" />
          <span>返回插件中心</span>
        </button>
        <button
          v-if="effectivePlugin.id !== 'api'"
          type="button"
          :disabled="activeSaving"
          class="h-9 px-4 rounded-xl bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-50"
          @click="handleSaveActive"
        >
          {{ activeSaving ? '保存中...' : '保存配置' }}
        </button>
      </div>
    </div>

      <!-- 1. 115 Connection -->
      <div v-if="effectivePlugin.id === 'cloud115'" class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
        <div class="loom-panel rounded-xl p-4 space-y-2.5">
          <div class="flex items-center justify-between text-xs">
            <label for="p115-cookie-input" class="font-semibold text-ink">115 Cookie（服务端 AES-GCM 加密保存）</label>
            <span v-if="p115Form.has_cookie" class="text-emerald-600 dark:text-emerald-400 font-medium">已保存</span>
          </div>
          <textarea
            id="p115-cookie-input"
            v-model="p115Form.cookie"
            rows="4"
            :placeholder="p115Form.has_cookie ? '已加密保存（留空保持不变，粘贴新 Cookie 则覆盖）' : '粘贴 UID=...; CID=...; SEID=...'"
            class="w-full p-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
          />
        </div>
        <div class="loom-panel rounded-xl p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-3">
          <div>
            <div class="text-sm font-semibold text-ink">云根目录 CID</div>
            <div class="text-xs text-ink-muted mt-0.5">
              作为离线下载、扫描与目录初始化的默认根锚点
            </div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto">
            <button
              type="button"
              :title="p115Form.cloud_root_cid ? `CID: ${p115Form.cloud_root_cid}` : ''"
              class="flex-1 sm:w-52 h-9 px-3 rounded-lg text-xs text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition-colors"
              @click="emit('open-picker', (f) => { p115Form.cloud_root_cid = f.cid; p115Form.cloud_root_name = f.name })"
            >
              <span class="truncate" :class="p115Form.cloud_root_cid ? 'text-ink font-medium' : 'text-ink-muted'">
                {{ displayCIDName(p115Form.cloud_root_cid, p115Form.cloud_root_name, '115 根目录（默认）') }}
              </span>
              <span
                v-if="p115Form.cloud_root_cid"
                role="button"
                aria-label="清空云根目录"
                class="text-ink-muted hover:text-red-600"
                @click.stop="p115Form.cloud_root_cid = ''; p115Form.cloud_root_name = ''"
              >
                <PluginIcon icon="x" class="w-3.5 h-3.5" />
              </span>
            </button>
            <button
              type="button"
              class="shrink-0 h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium whitespace-nowrap"
              @click="emit('open-picker', (f) => { p115Form.cloud_root_cid = f.cid; p115Form.cloud_root_name = f.name })"
            >
              选目录
            </button>
          </div>
        </div>
      </div>

      <!-- 2. Path & Mount Center -->
      <PathCenterView
        v-else-if="effectivePlugin.id === 'storage'"
        ref="pathCenterRef"
        :init-dirs-busy="initDirsBusy"
        :output-idx-stats="outputIdxStats"
        :output-idx-syncing="outputIdxSyncing"
        @open-picker="(v) => emit('open-picker', v)"
        @init-dirs="emit('init-dirs')"
        @sync-index="emit('sync-index')"
        @saved="(v) => emit('paths-saved', v)"
        @toast="(m) => emit('toast', m)"
      />

      <!-- 3. Unpack Policy -->
      <div v-else-if="effectivePlugin.id === 'unpack'" class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
        <div class="loom-panel rounded-xl divide-y divide-[var(--border-subtle)] overflow-hidden">
          <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
            <div>
              <div class="text-sm font-semibold text-ink">默认解压输出目录 CID</div>
              <div class="text-xs text-ink-muted mt-0.5">云解压与本地解压产物统一落地到此目录</div>
            </div>
            <div class="flex gap-2 w-full sm:w-auto">
              <button
                type="button"
                :title="unpackForm.extract_output_cid ? `CID: ${unpackForm.extract_output_cid}` : ''"
                class="flex-1 sm:w-52 h-9 px-3 rounded-lg text-xs text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0"
                @click="emit('open-picker', (f) => { unpackForm.extract_output_cid = f.cid; unpackForm.extract_output_name = f.name })"
              >
                <span class="truncate" :class="unpackForm.extract_output_cid ? 'text-ink font-medium' : 'text-ink-muted'">
                  {{ displayCIDName(unpackForm.extract_output_cid, unpackForm.extract_output_name, '留空则解压至源目录') }}
                </span>
                <span
                  v-if="unpackForm.extract_output_cid"
                  role="button"
                  aria-label="清空解压输出目录"
                  class="text-ink-muted hover:text-red-600"
                  @click.stop="unpackForm.extract_output_cid = ''; unpackForm.extract_output_name = ''"
                >
                  <PluginIcon icon="x" class="w-3.5 h-3.5" />
                </span>
              </button>
              <button
                type="button"
                class="shrink-0 h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium whitespace-nowrap"
                @click="emit('open-picker', (f) => { unpackForm.extract_output_cid = f.cid; unpackForm.extract_output_name = f.name })"
              >
                选目录
              </button>
            </div>
          </div>

          <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
            <div>
              <div class="text-sm font-semibold text-ink">解压成功后原压缩包处理</div>
              <div class="text-xs text-ink-muted mt-0.5">云端与本地解压统一复用此策略</div>
            </div>
            <select v-model="unpackForm.original_action" class="h-9 px-3 rounded-lg text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
              <option value="archive">移入归档区/原包留存（推荐）</option>
              <option value="keep">保留在原目录不动</option>
              <option value="delete">解压成功后直接删除原包</option>
            </select>
          </div>

          <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
            <div>
              <div class="text-sm font-semibold text-ink">本地 7-Zip 兜底与临时缓存</div>
              <div class="text-xs text-ink-muted mt-0.5">
                7-Zip 状态: {{ cacheStatus.sevenzip_available ? '已就绪' : '未检测到' }} · 当前缓存
                <span class="font-mono num-tabular text-ink">{{ cacheStatus.cache_mb || '0.0' }} MB</span>
              </div>
            </div>
            <button
              type="button"
              :disabled="cacheClearing"
              class="shrink-0 h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium whitespace-nowrap disabled:opacity-50"
              @click="emit('clear-cache')"
            >
              {{ cacheClearing ? '清理中...' : '清理残留缓存' }}
            </button>
          </div>
        </div>

        <div class="loom-panel rounded-xl divide-y divide-[var(--border-subtle)] overflow-hidden">
          <div class="px-4 py-3.5 flex items-center justify-between gap-4">
            <div>
              <div class="text-sm font-semibold text-ink">离线完成后自动接力云解压</div>
              <div class="text-xs text-ink-muted mt-0.5">115 离线任务完成后自动扫描落盘目录并提交压缩包云解压</div>
            </div>
            <ToggleSwitch v-model="unpackForm.auto_extract_offline" aria-label="离线完成后自动接力云解压" />
          </div>
          <div class="px-4 py-3.5 flex items-center justify-between gap-4">
            <div>
              <div class="text-sm font-semibold text-ink">按当天日期创建子目录（YYYY-MM-DD）</div>
              <div class="text-xs text-ink-muted mt-0.5">解压产物落盘到「解压输出/YYYY-MM-DD/」，便于整理与折叠</div>
            </div>
            <ToggleSwitch v-model="unpackForm.output_date_dir" aria-label="按当天日期创建子目录" />
          </div>
          <div class="px-4 py-3.5 flex items-center justify-between gap-4">
            <div>
              <div class="text-sm font-semibold text-ink">自动去除多余嵌套目录</div>
              <div class="text-xs text-ink-muted mt-0.5">避免解压后出现同名文件夹多层嵌套</div>
            </div>
            <ToggleSwitch v-model="unpackForm.squash_root" aria-label="自动去除多余嵌套目录" />
          </div>
        </div>
      </div>

      <!-- 4. Password Book -->
      <div v-else-if="effectivePlugin.id === 'passwords'" class="loom-panel rounded-xl p-4 space-y-2.5">
        <div class="flex items-center justify-between gap-2">
          <label for="pwd-book-textarea" class="text-xs font-medium text-ink-secondary">
            每行一条常用解压密码，服务端加密存储，云解压与本地解压自动依次尝试
          </label>
          <span class="text-xs font-mono num-tabular text-ink-muted">
            {{ pwdLineModel.split(/\r?\n/).filter((x) => x.trim()).length }} 条
          </span>
        </div>
        <textarea
          id="pwd-book-textarea"
          v-model="pwdLineModel"
          rows="14"
          placeholder="每行一条密码"
          class="w-full min-h-[40vh] p-3.5 rounded-lg font-mono text-sm leading-6 bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent resize-y"
        />
      </div>

      <!-- 5. OCR Sidecar -->
      <div v-else-if="effectivePlugin.id === 'ocr'" class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
        <div class="loom-panel rounded-xl divide-y divide-[var(--border-subtle)] overflow-hidden">
          <div class="px-4 py-3.5 flex items-center justify-between gap-4">
            <div>
              <div class="text-sm font-semibold text-ink">启用独立 OCR 容器（loom-ocr）</div>
              <div class="text-xs text-ink-muted mt-0.5">空闲 10 分钟自动卸载模型，极低常驻内存</div>
            </div>
            <ToggleSwitch v-model="ocrForm.enabled" aria-label="启用独立 OCR 容器" />
          </div>
          <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
            <label for="ocr-endpoint-input" class="text-xs font-medium text-ink">服务地址</label>
            <div class="flex gap-2 w-full sm:w-auto">
              <input
                id="ocr-endpoint-input"
                v-model="ocrForm.endpoint"
                placeholder="http://loom-ocr:8080"
                class="flex-1 sm:w-56 h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
              />
              <button
                type="button"
                class="shrink-0 h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium whitespace-nowrap"
                @click="emit('ping-ocr')"
              >
                检测连接
              </button>
            </div>
          </div>
          <div v-if="ocrPingStatus" class="px-4 py-2.5 text-xs text-ink-secondary bg-subtle/40">
            {{ ocrPingStatus }}
          </div>
        </div>

        <div class="loom-panel rounded-xl p-4 space-y-2.5 text-xs">
          <div class="font-semibold text-ink">按需启停命令（NAS 终端执行）</div>
          <div
            v-for="cmd in ['docker compose --profile ocr up -d loom-ocr', 'docker compose stop loom-ocr']"
            :key="cmd"
            class="flex items-center justify-between gap-2 bg-subtle border border-subtle px-3 py-2 rounded-lg font-mono text-ink"
          >
            <span class="truncate">{{ cmd }}</span>
            <button type="button" class="shrink-0 text-accent hover:underline font-sans font-medium" @click="copyText(cmd)">
              复制
            </button>
          </div>
        </div>
      </div>

      <!-- 6. Categories -->
      <div v-else-if="effectivePlugin.id === 'categories' && rules" class="space-y-4">
        <div class="loom-panel rounded-xl px-4 py-3.5 flex items-center justify-between gap-4">
          <div>
            <div class="text-sm font-semibold text-ink">拆分「写真套包」为视频与图集</div>
            <div class="text-xs text-ink-muted mt-0.5">关闭时默认整目录原子移动，保护混合图与视频套包不被拆散</div>
          </div>
          <ToggleSwitch v-model="rules.split_photo_set" aria-label="拆分写真套包" />
        </div>

        <div class="grid grid-cols-1 xl:grid-cols-12 gap-4 items-start">
          <div class="xl:col-span-4 space-y-2.5">
            <div class="flex items-center justify-between px-0.5">
              <span class="text-xs font-semibold text-ink-secondary">分类列表（按优先级匹配）</span>
              <button
                type="button"
                class="h-7 px-2.5 rounded-md bg-accent/10 text-accent text-xs font-semibold hover:bg-accent hover:text-accent-fg transition-colors"
                @click="addCategory"
              >
                + 新增分类
              </button>
            </div>
            <div class="loom-panel rounded-xl divide-y divide-[var(--border-subtle)] overflow-hidden">
              <div
                v-for="c in sortedCategories"
                :key="c.id"
                class="px-3.5 py-3 flex items-center justify-between gap-3 cursor-pointer transition-colors"
                :class="selectedCategory?.id === c.id ? 'bg-accent/10 border-l-2 border-l-[rgb(var(--accent))]' : 'hover:bg-subtle/50'"
                @click="selectedCatId = c.id"
              >
                <div class="min-w-0">
                  <div class="flex items-center gap-1.5">
                    <span class="text-xs font-semibold text-ink truncate">{{ c.name || '未命名分类' }}</span>
                    <span v-if="!c.builtin" class="px-1.5 py-0.5 rounded text-[11px] font-medium bg-accent/10 text-accent shrink-0">
                      自定义
                    </span>
                  </div>
                  <div class="text-[11px] text-ink-muted font-mono mt-0.5">
                    优先级 {{ c.priority }} · {{ categoryModeLabel(c.mode) }}
                  </div>
                </div>
                <div @click.stop><ToggleSwitch v-model="c.enabled" :aria-label="`启用分类 ${c.name}`" /></div>
              </div>
            </div>
          </div>

          <div v-if="selectedCategory" class="xl:col-span-8 loom-panel rounded-xl p-5 space-y-4">
            <div class="flex items-center justify-between gap-3 pb-3.5 border-b border-subtle">
              <div>
                <div class="text-base font-semibold text-ink">{{ selectedCategory.name || '未命名分类' }}</div>
                <div class="text-xs text-ink-muted mt-0.5">编辑完成后点击右上角「保存配置」生效</div>
              </div>
              <button
                v-if="!selectedCategory.builtin"
                type="button"
                class="h-8 px-3 rounded-lg text-xs font-semibold text-red-600 dark:text-red-400 hover:bg-red-500/10"
                @click="removeCategory(selectedCategory.id)"
              >
                删除分类
              </button>
              <span v-else class="px-2 py-0.5 rounded-md bg-subtle text-xs font-medium text-ink-muted">内置分类</span>
            </div>

            <div class="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
              <label class="space-y-1">
                <span class="block text-xs font-medium text-ink-secondary">分类名称</span>
                <input v-model="selectedCategory.name" placeholder="例如: 电影 / 动漫" class="w-full h-9 px-3 rounded-lg text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
              </label>
              <label class="space-y-1">
                <span class="block text-xs font-medium text-ink-secondary">目标归档子目录</span>
                <input v-model="selectedCategory.target_path" placeholder="例如: 影视/动漫" class="w-full h-9 px-3 rounded-lg text-sm font-mono bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
              </label>
              <label class="space-y-1">
                <span class="block text-xs font-medium text-ink-secondary">匹配模式</span>
                <div v-if="isSystemFixedCategory(selectedCategory)" class="h-9 px-3 rounded-lg text-xs bg-subtle/40 border border-subtle flex items-center text-ink-muted">
                  {{ categoryModeLabel(selectedCategory.mode) }}（内置固定）
                </div>
                <select v-else v-model="selectedCategory.mode" class="w-full h-9 px-2.5 rounded-lg text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
                  <option value="keyword_sub">关键词 / 子分类</option>
                  <option value="archive">压缩包分类</option>
                  <option value="date_tree">按年月分目录</option>
                </select>
              </label>
              <label class="space-y-1">
                <span class="block text-xs font-medium text-ink-secondary">优先级（越小越先匹配）</span>
                <input v-model.number="selectedCategory.priority" type="number" min="1" max="99" class="w-full h-9 px-3 rounded-lg text-sm font-mono bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
              </label>
            </div>

            <template v-if="!isSystemFixedCategory(selectedCategory)">
              <div class="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
                <label class="space-y-1">
                  <span class="block text-xs font-medium text-ink-secondary">匹配关键词（逗号分隔）</span>
                  <input
                    :value="joinTagList(selectedCategory.keywords)"
                    placeholder="例如: 4K, 蓝光, 纪录片"
                    class="w-full h-9 px-3 rounded-lg text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
                    @change="selectedCategory.keywords = parseTagList($event.target.value)"
                  />
                </label>
                <label class="space-y-1">
                  <span class="block text-xs font-medium text-ink-secondary">匹配扩展名（逗号分隔）</span>
                  <input
                    :value="joinTagList(selectedCategory.extensions)"
                    placeholder="例如: .zip, .rar, .7z"
                    class="w-full h-9 px-3 rounded-lg text-sm font-mono bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
                    @change="selectedCategory.extensions = parseTagList($event.target.value)"
                  />
                </label>
              </div>

              <div v-if="selectedCategory.mode === 'keyword_sub' || selectedCategory.mode === 'archive'" class="space-y-2.5 pt-1">
                <div class="flex items-center justify-between gap-2">
                  <span class="text-xs font-semibold text-ink">二级子目录规则</span>
                  <button
                    type="button"
                    class="h-7 px-2.5 rounded-md border border-subtle bg-surface hover:border-strong text-xs font-medium text-ink-secondary"
                    @click="addCategorySubRule(selectedCategory)"
                  >
                    + 添加子目录
                  </button>
                </div>
                <div v-if="!(selectedCategory.sub_rules && selectedCategory.sub_rules.length)" class="text-xs text-ink-muted px-3.5 py-2.5 rounded-lg bg-subtle/40 border border-subtle">
                  暂无二级子目录规则，可填写上方「匹配关键词」或点击添加子目录。
                </div>
                <div v-else class="space-y-2">
                  <div v-for="(sr, sIdx) in selectedCategory.sub_rules" :key="sIdx" class="flex flex-col sm:flex-row items-stretch sm:items-center gap-2">
                    <input v-model="sr.folder" placeholder="子目录名（如 动漫）" class="sm:w-44 h-9 px-3 rounded-lg text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
                    <input
                      :value="joinTagList(sr.keywords)"
                      placeholder="命中关键词，逗号分隔"
                      class="flex-1 h-9 px-3 rounded-lg text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
                      @change="sr.keywords = parseTagList($event.target.value)"
                    />
                    <button type="button" class="h-9 px-2.5 rounded-lg text-xs text-red-600 dark:text-red-400 hover:bg-red-500/10 shrink-0" @click="removeCategorySubRule(selectedCategory, sIdx)">
                      删除
                    </button>
                  </div>
                </div>
              </div>
            </template>
          </div>
        </div>
      </div>

      <!-- 7. Naming Words -->
      <div v-else-if="effectivePlugin.id === 'naming' && rules" class="loom-panel rounded-xl p-5 space-y-4">
        <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
          <div>
            <div class="text-sm font-semibold text-ink">自动剥离的推广前缀与水印词（{{ namingWordsList.length }} 条）</div>
            <p class="text-xs text-ink-muted mt-0.5">支持胶囊快速增删或切换批量文本一次粘贴</p>
          </div>
          <div class="inline-flex rounded-lg bg-subtle p-0.5 border border-subtle shrink-0 self-start">
            <button type="button" class="px-3 py-1 rounded-md text-xs font-medium transition-colors" :class="!namingBatchMode ? 'bg-surface text-accent font-semibold shadow-sm' : 'text-ink-muted'" @click="namingBatchMode = false">
              胶囊视图
            </button>
            <button type="button" class="px-3 py-1 rounded-md text-xs font-medium transition-colors" :class="namingBatchMode ? 'bg-surface text-accent font-semibold shadow-sm' : 'text-ink-muted'" @click="namingBatchMode = true">
              批量文本
            </button>
          </div>
        </div>

        <template v-if="!namingBatchMode">
          <div class="flex gap-2 max-w-xl">
            <input
              v-model="newNamingWord"
              placeholder="输入要剥离的前缀词（支持逗号一次加多个），按回车添加"
              class="flex-1 h-9 px-3 rounded-lg text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
              @keyup.enter="addNamingWords"
            />
            <button type="button" class="shrink-0 h-9 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold" @click="addNamingWords">
              添加词条
            </button>
          </div>
          <div class="flex flex-wrap gap-2">
            <span
              v-for="(word, idx) in namingWordsList"
              :key="word + idx"
              class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs bg-subtle border border-subtle text-ink"
            >
              <span>{{ word }}</span>
              <button type="button" :aria-label="`移除 ${word}`" class="text-ink-muted hover:text-red-600" @click="removeNamingWord(idx)">
                <PluginIcon icon="x" class="w-3 h-3" />
              </button>
            </span>
          </div>
        </template>
        <textarea
          v-else
          v-model="stripPrefixModel"
          rows="16"
          placeholder="每行一条前缀词或水印词"
          class="w-full min-h-[42vh] p-3.5 rounded-lg text-sm font-mono leading-6 bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent resize-y"
        />
      </div>

      <!-- 8. Regex Rules + Live Test Lab -->
      <div v-else-if="effectivePlugin.id === 'regex_rules' && rules" class="grid grid-cols-1 xl:grid-cols-12 gap-4 items-start">
        <div class="xl:col-span-7 space-y-3">
          <div class="flex items-center justify-between gap-2">
            <span class="text-xs font-semibold text-ink-secondary">清洗规则列表（按顺序依次执行）</span>
            <button
              type="button"
              class="h-8 px-3 rounded-lg bg-accent/10 text-accent text-xs font-semibold hover:bg-accent hover:text-accent-fg transition-colors"
              @click="addRegexRule"
            >
              + 新增正则
            </button>
          </div>
          <div v-for="(rx, idx) in rules.clean_options?.regex_rules || []" :key="rx.id || idx" class="loom-panel rounded-xl p-3.5 space-y-2.5">
            <div class="flex items-center gap-2.5 flex-wrap">
              <ToggleSwitch v-model="rx.enabled" :aria-label="`启用正则 ${rx.name}`" />
              <input v-model="rx.name" placeholder="规则名称" class="flex-1 min-w-[140px] h-8 px-2.5 rounded-lg text-xs font-medium bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
              <select v-model="rx.mode" class="h-8 px-2.5 rounded-lg text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
                <option value="strip">清除匹配片段</option>
                <option value="meaningless">判定无意义主名</option>
              </select>
              <button type="button" class="h-8 px-2.5 rounded-lg text-xs font-medium text-red-600 dark:text-red-400 hover:bg-red-500/10" @click="rules.clean_options.regex_rules.splice(idx, 1)">
                删除
              </button>
            </div>
            <input v-model="rx.pattern" placeholder="Go 正则表达式" class="w-full h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
          </div>
        </div>

        <div class="xl:col-span-5 xl:sticky xl:top-0 loom-panel rounded-xl p-4 space-y-3.5">
          <div>
            <div class="text-sm font-semibold text-ink">实时试跑实验室</div>
            <p class="text-xs text-ink-muted mt-0.5">输入测试文件名点击试跑，观察每条规则命中状态</p>
          </div>
          <div class="space-y-2">
            <div class="flex gap-2">
              <input
                v-model="previewInput"
                placeholder="输入测试文件名查看清洗对比..."
                class="flex-1 h-9 px-3 rounded-lg text-xs font-mono bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
                @keyup.enter="runRulePreview"
              />
              <button type="button" class="shrink-0 h-9 px-3.5 rounded-lg bg-accent hover:bg-accent-hover text-accent-fg text-xs font-semibold" @click="runRulePreview">
                试跑
              </button>
            </div>
            <div class="flex flex-wrap gap-1.5">
              <button
                v-for="sample in ['https://abc.vip_【今日12月07日】高清测试视频(1).mkv', '【2025酒店偷拍】最新流出(2).mp4', 'VID_20251207.mp4']"
                :key="sample"
                type="button"
                class="text-xs px-2 py-1 rounded-md bg-subtle border border-subtle text-ink-secondary hover:text-ink transition-colors"
                @click="previewInput = sample; runRulePreview()"
              >
                示例: {{ sample.slice(0, 14) }}...
              </button>
            </div>
          </div>
          <div v-if="previewOutput" class="px-3.5 py-2.5 rounded-lg bg-emerald-500/10 border border-emerald-500/25 space-y-0.5">
            <div class="text-xs font-medium text-emerald-700 dark:text-emerald-300">服务端清洗结果</div>
            <div class="text-xs font-mono font-semibold text-emerald-800 dark:text-emerald-200 break-all">{{ previewOutput }}</div>
          </div>
          <div class="space-y-1.5">
            <div class="text-xs font-medium text-ink-muted">逐条规则状态</div>
            <div v-for="(st, sIdx) in regexTrace" :key="sIdx" class="flex items-center justify-between gap-2 px-3 py-1.5 rounded-lg bg-subtle/60 text-xs">
              <span class="truncate text-ink-secondary">{{ st.name }}</span>
              <span v-if="st.error" class="text-red-600 dark:text-red-400 font-medium shrink-0">语法待校验</span>
              <span v-else-if="st.matched" class="px-2 py-0.5 rounded-full bg-accent/10 text-accent font-semibold shrink-0">已命中</span>
              <span v-else class="text-ink-muted shrink-0">未命中</span>
            </div>
          </div>
        </div>
      </div>

      <!-- 9. Standardized Modular Built-in Plugins (web/src/plugins/registry.js) -->
      <component
        v-else-if="getPluginComponent(effectivePlugin.id)"
        :is="getPluginComponent(effectivePlugin.id)"
        ref="customPluginRef"
        :key="effectivePlugin.id"
        :plugin="effectivePlugin"
        :rules="rules"
        :git-plan-cfg="gitPlanCfg"
        @open-picker="(v) => emit('open-picker', v)"
        @saved="emit('reload-all')"
        @jump-workbench="emit('jump-workbench', false)"
        @toast="(m) => emit('toast', m)"
      />

      <!-- 10. Extra Built-in Plugins -->
      <div v-else class="loom-panel rounded-xl p-5">
        <PluginFormsExtra
          ref="extraFormRef"
          :key="effectivePlugin.id"
          :plugin-id="effectivePlugin.id"
          :rules="rules"
          :git-plan-cfg="gitPlanCfg"
          @open-picker="(v) => emit('open-picker', v)"
          @save-rules="(r, m) => emit('save-rules-payload', r, m)"
          @save-git="emit('save-git')"
          @saved="emit('reload-all')"
          @toast="(m) => emit('toast', m)"
          @jump-workbench="emit('jump-workbench', true)"
        />
      </div>
  </section>
</template>

<script setup>
import { ref, watch, onMounted } from 'vue'
import { api } from '../api/client'
import ToggleSwitch from './ToggleSwitch.vue'

const props = defineProps({
  pluginId: { type: String, required: true },
  rules: { type: Object, default: null },
  gitPlanCfg: { type: Object, required: true }
})
const emit = defineEmits(['open-picker', 'save-rules', 'save-git', 'toast', 'jump-workbench'])

const saving = ref(false)
const testing = ref(false)
const foldingRunning = ref(false)
let loadSeq = 0

// 1. Sources
const sources = ref([])
const newSrc = ref({ kind: 'cloud_115', name: '', target: '', enabled: true })

// 2. Year rules (bound to props.rules)
const yearForm = ref({ delete_before_year: 2020, overridesText: '' })

// 3. Junk & Dedup (bound to props.rules)
const junkForm = ref({ small_video_mb: 100, ad_keyword_max_mb: 20, dedup_keep_policy: 'cleanest', ad_exts_text: '', ad_keywords_text: '' })

// 4. Media extensions (bound to props.rules)
const mediaForm = ref({ video: '', image: '', audio: '', archive: '', subtitle: '' })

// 5. Schedules
const schedules = ref([])

// 6. Folding
const folding = ref({ enabled: false, keep_days: 7, parent_cid: '', parent_name: '', clean_empty: true, archive_title: '历史归档' })

// 7. Telegram
const tg = ref({ enabled: false, bot_token: '', has_token: false, chat_id: '', api_base: '', proxy_url: '', bot_menu: true, notify_done: true, notify_failed: true, notify_archive: true })

// 8. Webhook
const wh = ref({ enabled: false, preset: 'bark', url: '', secret: '', has_secret: false, notify_done: true, notify_failed: true, notify_archive: true })

// 9. Bark Trigger
const bark = ref({ enabled: false, device_key: '', window_sec: 90, scan_cid: '', scan_name: '', bark_prefix: '', auto_extract: true, forward_url: '' })
const barkMeta = ref({ active_signals: 0, last_signal_at: 0, last_summary: '' })

// 10. API Tokens
const tokens = ref([])
const newTokenName = ref('')
const createdPlainToken = ref('')

function syncFromRules() {
  const r = props.rules
  if (!r) return
  yearForm.value = {
    delete_before_year: r.delete_before_year || 2020,
    overridesText: (r.folder_year_overrides || []).map((x) => `${x.keyword || x.folder}=${x.year}`).join('\n')
  }
  junkForm.value = {
    small_video_mb: r.small_video_mb ?? 100,
    ad_keyword_max_mb: r.ad_keyword_max_mb ?? 20,
    dedup_keep_policy: r.dedup_keep_policy || 'cleanest',
    ad_exts_text: (r.ad_exts || []).join(', '),
    ad_keywords_text: (r.ad_keywords || []).join('\n')
  }
  const me = r.media_extensions || {}
  mediaForm.value = {
    video: (me.video || ['.mp4', '.mkv', '.avi', '.mov', '.wmv', '.ts', '.m2ts', '.flv', '.webm']).join(', '),
    image: (me.image || ['.jpg', '.jpeg', '.png', '.webp', '.gif', '.bmp']).join(', '),
    audio: (me.audio || ['.mp3', '.flac', '.wav', '.aac', '.m4a', '.ogg']).join(', '),
    archive: (me.archive || ['.zip', '.rar', '.7z', '.tar', '.gz', '.001']).join(', '),
    subtitle: (me.subtitle || ['.srt', '.ass', '.ssa', '.vtt', '.sub']).join(', ')
  }
}

async function loadPluginData(id) {
  const seq = ++loadSeq
  syncFromRules()
  try {
    if (id === 'sources') {
      const res = await api('/api/v1/settings/sources')
      if (seq === loadSeq) sources.value = res.items || []
    } else if (id === 'schedules') {
      const res = await api('/api/v1/settings/schedules')
      if (seq === loadSeq) schedules.value = res.items || []
    } else if (id === 'folding') {
      const res = await api('/api/v1/settings/folding')
      if (seq === loadSeq) folding.value = { ...folding.value, ...res }
    } else if (id === 'telegram') {
      const res = await api('/api/v1/settings/telegram')
      if (seq === loadSeq) tg.value = { ...tg.value, ...res, bot_token: '' }
    } else if (id === 'webhook') {
      const res = await api('/api/v1/settings/webhook')
      if (seq === loadSeq) wh.value = { ...wh.value, ...res, secret: '' }
    } else if (id === 'bark_trigger') {
      const res = await api('/api/v1/settings/bark-trigger')
      if (seq === loadSeq) {
        if (res.config) bark.value = { ...bark.value, ...res.config }
        barkMeta.value = { active_signals: res.active_signals || 0, last_signal_at: res.last_signal_at || 0, last_summary: res.last_summary || '' }
      }
    } else if (id === 'api') {
      const res = await api('/api/v1/settings/tokens')
      if (seq === loadSeq) tokens.value = res.items || []
    }
  } catch (e) {
    emit('toast', e.message)
  }
}

onMounted(() => loadPluginData(props.pluginId))
watch(() => props.pluginId, (id) => loadPluginData(id))
watch(() => props.rules, () => syncFromRules(), { deep: true })

function addSourceItem() {
  if (!newSrc.value.target.trim()) {
    emit('toast', '请填写 115 目录 CID 或本地路径')
    return
  }
  sources.value.push({
    id: `src_${Date.now()}`,
    kind: newSrc.value.kind,
    name: newSrc.value.name.trim() || newSrc.value.target.trim(),
    target: newSrc.value.target.trim(),
    enabled: true
  })
  newSrc.value = { kind: 'cloud_115', name: '', target: '', enabled: true }
}

function removeSourceItem(idx) {
  sources.value.splice(idx, 1)
}

function pickSourceFolder() {
  if (newSrc.value.kind === 'local_dir') {
    emit('open-picker', {
      mode: 'local',
      allowSwitch: true,
      onSelect: (f) => {
        if (f.mode === 'local') {
          newSrc.value.kind = 'local_dir'
          newSrc.value.target = f.path
          newSrc.value.name = f.name || f.path
        } else {
          newSrc.value.kind = 'cloud_115'
          newSrc.value.target = f.cid
          newSrc.value.name = f.name
        }
      }
    })
    return
  }
  emit('open-picker', {
    mode: 'cloud_115',
    allowSwitch: true,
    onSelect: (f) => {
      if (f.mode === 'local') {
        newSrc.value.kind = 'local_dir'
        newSrc.value.target = f.path
        newSrc.value.name = f.name || f.path
      } else {
        newSrc.value.kind = 'cloud_115'
        newSrc.value.target = f.cid
        newSrc.value.name = f.name
      }
    }
  })
}

async function saveSources() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/sources', { method: 'PUT', body: { items: sources.value } })
    sources.value = res.items || []
    emit('toast', '监控来源配置已保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

function saveYearRules() {
  if (!props.rules) return
  const next = JSON.parse(JSON.stringify(props.rules))
  next.delete_before_year = Number(yearForm.value.delete_before_year) || 2020
  next.folder_year_overrides = yearForm.value.overridesText
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l.includes('='))
    .map((l) => {
      const i = l.lastIndexOf('=')
      return { keyword: l.slice(0, i).trim(), year: Number(l.slice(i + 1).trim()) || 2025 }
    })
  emit('save-rules', next, '年份与日期规则已保存')
}

function splitTokens(str) {
  return String(str || '').split(/[,，\n]/).map((s) => s.trim()).filter(Boolean)
}

function saveJunkRules() {
  if (!props.rules) return
  const next = JSON.parse(JSON.stringify(props.rules))
  next.small_video_mb = Number(junkForm.value.small_video_mb) || 0
  next.ad_keyword_max_mb = Number(junkForm.value.ad_keyword_max_mb) || 0
  next.dedup_keep_policy = junkForm.value.dedup_keep_policy || 'cleanest'
  next.ad_exts = splitTokens(junkForm.value.ad_exts_text)
  next.ad_keywords = splitTokens(junkForm.value.ad_keywords_text)
  emit('save-rules', next, '广告过滤与查重规则已保存')
}

function saveMediaExts() {
  if (!props.rules) return
  const next = JSON.parse(JSON.stringify(props.rules))
  next.media_extensions = {
    video: splitTokens(mediaForm.value.video),
    image: splitTokens(mediaForm.value.image),
    audio: splitTokens(mediaForm.value.audio),
    archive: splitTokens(mediaForm.value.archive),
    subtitle: splitTokens(mediaForm.value.subtitle)
  }
  emit('save-rules', next, '媒体文件扩展名已保存')
}

function addSchedule() {
  schedules.value.push({
    id: `sched_${Date.now()}`,
    name: `定时归档 #${schedules.value.length + 1}`,
    enabled: true,
    cron_expr: '0 3 * * *',
    target_cid: '',
    output_root_cid: '',
    depth: 3,
    policy: 'plan_only',
    max_auto_items: 50
  })
}

function removeSchedule(idx) {
  schedules.value.splice(idx, 1)
}

function pickScheduleTarget(idx) {
  emit('open-picker', (f) => {
    schedules.value[idx].target_cid = f.cid
    if (!schedules.value[idx].name || schedules.value[idx].name.startsWith('定时归档')) {
      schedules.value[idx].name = `定时归档：${f.name}`
    }
  })
}

async function saveSchedules() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/schedules', { method: 'PUT', body: { items: schedules.value } })
    schedules.value = res.items || []
    emit('toast', '定时自动归档计划已保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

function pickFoldingParent() {
  emit('open-picker', (f) => {
    folding.value.parent_cid = f.cid
    folding.value.parent_name = f.name
  })
}

async function saveFolding() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/folding', { method: 'PUT', body: folding.value })
    if (res.config) folding.value = res.config
    if (props.rules) {
      const next = JSON.parse(JSON.stringify(props.rules))
      next.auto_clean_empty_date_shells = !!folding.value.clean_empty
      emit('save-rules', next, '日期目录自动折叠策略已保存')
    } else {
      emit('toast', '日期目录自动折叠策略已保存')
    }
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function saveTelegram() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/telegram', { method: 'PUT', body: tg.value })
    if (res.config) tg.value = { ...tg.value, ...res.config, bot_token: '' }
    emit('toast', 'Telegram 通知配置已加密保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function testTelegram() {
  testing.value = true
  try {
    await api('/api/v1/settings/telegram/test', { method: 'POST' })
    emit('toast', 'Telegram 测试消息已发送，请检查聊天窗口')
  } catch (e) { emit('toast', e.message) }
  finally { testing.value = false }
}

async function saveWebhook() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/webhook', { method: 'PUT', body: wh.value })
    if (res.config) wh.value = { ...wh.value, ...res.config, secret: '' }
    emit('toast', 'Webhook 回调配置已保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function testWebhook() {
  testing.value = true
  try {
    await api('/api/v1/settings/webhook/test', { method: 'POST' })
    emit('toast', 'Webhook 测试回调发送成功')
  } catch (e) { emit('toast', e.message) }
  finally { testing.value = false }
}

async function createToken() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/tokens', { method: 'POST', body: { name: newTokenName.value } })
    createdPlainToken.value = res.token || ''
    newTokenName.value = ''
    await loadPluginData('api')
    emit('toast', '已生成新令牌，请立即复制保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function deleteToken(id) {
  try {
    await api(`/api/v1/settings/tokens/${id}`, { method: 'DELETE' })
    tokens.value = tokens.value.filter((t) => t.id !== id)
    emit('toast', '令牌已吊销')
  } catch (e) { emit('toast', e.message) }
}

async function copyVal(text, label = '已复制') {
  try {
    await navigator.clipboard.writeText(text)
    emit('toast', label)
  } catch {
    emit('toast', '复制失败，请手动选中复制')
  }
}

const sampleCurl = `curl -X POST http://<NAS_IP>:5656/api/v1/tasks/magnet \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer <你的令牌>" \\
  -d '{"text":"magnet:?xt=urn:btih:..."}'`

async function runFoldingNow() {
  foldingRunning.value = true
  try {
    const res = await api('/api/v1/folding/run', { method: 'POST', timeoutMs: 60000 })
    emit('toast', `日期目录折叠完成：共收纳 ${res.moved || 0} 个过期目录`)
  } catch (e) { emit('toast', e.message) }
  finally { foldingRunning.value = false }
}

function pickBarkScanDir() {
  emit('open-picker', (f) => {
    bark.value.scan_cid = f.cid
    bark.value.scan_name = f.name
  })
}

function resetBarkKey() {
  const bytes = new Uint8Array(12)
  crypto.getRandomValues(bytes)
  bark.value.device_key = 'loom_' + Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

function barkEndpointURL() {
  const base = typeof window !== 'undefined' ? window.location.origin : 'http://<NAS_IP>:5656'
  return `${base}/api/v1/bark/${bark.value.device_key || '<key>'}`
}

async function saveBarkTrigger() {
  saving.value = true
  try {
    const res = await api('/api/v1/settings/bark-trigger', { method: 'PUT', body: bark.value })
    if (res.config) bark.value = { ...bark.value, ...res.config }
    emit('toast', 'Bark 联动触发配置已保存')
  } catch (e) { emit('toast', e.message) }
  finally { saving.value = false }
}

async function testBarkTrigger() {
  testing.value = true
  try {
    const res = await api('/api/v1/settings/bark-trigger/test', { method: 'POST' })
    emit('toast', `已模拟收到 Bark 信号，将在 ${res.window_sec || 90} 秒合并窗口到期后触发扫描`)
    await loadPluginData('bark_trigger')
  } catch (e) { emit('toast', e.message) }
  finally { testing.value = false }
}

function save() {
  const id = props.pluginId
  if (id === 'sources') return saveSources()
  if (id === 'year_rules') return saveYearRules()
  if (id === 'junk') return saveJunkRules()
  if (id === 'media_exts') return saveMediaExts()
  if (id === 'schedules') return saveSchedules()
  if (id === 'folding') return saveFolding()
  if (id === 'ai') return emit('save-git')
  if (id === 'telegram') return saveTelegram()
  if (id === 'webhook') return saveWebhook()
  if (id === 'bark_trigger') return saveBarkTrigger()
}

defineExpose({ save, saving })
</script>

<template>
  <!-- 1. Sources -->
  <div v-if="pluginId === 'sources'" class="space-y-4">
    <p class="text-xs text-ink-secondary">管理需要持续关注的 115 云端目录或本地 NAS 目录，便于快速进入工作台扫描与归档。</p>
    <div class="grid grid-cols-1 md:grid-cols-4 gap-2">
      <select v-model="newSrc.kind" @change="newSrc.target = ''" class="h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent">
        <option value="cloud_115">115 云目录</option>
        <option value="local_dir">本地 NAS 目录</option>
      </select>
      <input v-model="newSrc.name" placeholder="来源名称（如 115 离线目录）" class="h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      <div class="flex gap-1.5">
        <input v-model="newSrc.target" :placeholder="newSrc.kind === 'cloud_115' ? '目录 CID' : '/media/downloads'" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
        <button class="shrink-0 h-10 px-2.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="pickSourceFolder">选目录</button>
      </div>
      <button class="h-10 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold hover:bg-subtle" @click="addSourceItem">+ 添加来源</button>
    </div>
    <div v-if="!sources.length" class="py-6 text-center text-xs text-ink-muted border border-dashed border-subtle rounded-xl">暂未配置监控来源</div>
    <div v-else class="space-y-2">
      <div v-for="(s, i) in sources" :key="s.id || i" class="flex items-center justify-between gap-2 p-3 rounded-xl border border-subtle">
        <div class="flex items-center gap-2.5 min-w-0">
          <input type="checkbox" v-model="s.enabled" class="w-4 h-4 accent-blue-600" />
          <span class="px-2 py-0.5 rounded text-[11px] font-semibold bg-subtle">{{ s.kind === 'cloud_115' ? '115 云端' : '本地目录' }}</span>
          <div class="min-w-0">
            <div class="text-sm font-semibold truncate">{{ s.name }}</div>
            <div class="text-xs font-mono text-ink-muted truncate">{{ s.target }}</div>
          </div>
        </div>
        <button class="text-xs text-rose-500 font-semibold shrink-0" @click="removeSourceItem(i)">删除</button>
      </div>
    </div>
  </div>

  <!-- 2. Year Rules -->
  <div v-else-if="pluginId === 'year_rules'" class="space-y-4">
    <div>
      <label class="block text-xs font-semibold text-ink-secondary mb-1.5">旧资源年份阈值（早于该年份的资源归入待清理/低优先级）</label>
      <input v-model.number="yearForm.delete_before_year" type="number" min="1990" max="2035" class="w-40 h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <div>
      <label class="block text-xs font-semibold text-ink-secondary mb-1.5">指定目录强制年份映射（每行一条，格式：目录名=年份，如 2024合集=2024）</label>
      <textarea v-model="yearForm.overridesText" rows="5" placeholder="经典收藏=2023&#10;年度精选=2025" class="w-full p-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent"></textarea>
    </div>
  </div>

  <!-- 3. Junk & Dedup -->
  <div v-else-if="pluginId === 'junk'" class="space-y-4">
    <div class="grid grid-cols-1 md:grid-cols-3 gap-3">
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">小视频过滤阈值（MB）</label>
        <input v-model.number="junkForm.small_video_mb" type="number" min="0" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">含广告词文件体积上限（MB）</label>
        <input v-model.number="junkForm.ad_keyword_max_mb" type="number" min="0" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">同 SHA1 查重保留策略</label>
        <select v-model="junkForm.dedup_keep_policy" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent">
          <option value="cleanest">保留命名最干净的</option>
          <option value="newest">保留最新上传的</option>
          <option value="oldest">保留最早上传的</option>
        </select>
      </div>
    </div>
    <div>
      <label class="block text-xs font-semibold text-ink-secondary mb-1.5">广告/垃圾文件后缀（逗号分隔）</label>
      <input v-model="junkForm.ad_exts_text" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <div>
      <label class="block text-xs font-semibold text-ink-secondary mb-1.5">广告关键词（每行一个或逗号分隔）</label>
      <textarea v-model="junkForm.ad_keywords_text" rows="5" class="w-full p-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent"></textarea>
    </div>
  </div>

  <!-- 4. Media Extensions -->
  <div v-else-if="pluginId === 'media_exts'" class="space-y-3.5">
    <p class="text-xs text-ink-secondary">逗号分隔，需带英文句点（如 `.mp4, .mkv`），决定扫描时的资源类型识别与套包绑定。</p>
    <div v-for="field in [
      { key: 'video', label: '视频扩展名' },
      { key: 'image', label: '图片扩展名' },
      { key: 'audio', label: '音频扩展名' },
      { key: 'archive', label: '压缩包扩展名' },
      { key: 'subtitle', label: '字幕/伴随文件扩展名' }
    ]" :key="field.key">
      <label class="block text-xs font-semibold text-ink-secondary mb-1">{{ field.label }}</label>
      <input v-model="mediaForm[field.key]" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
  </div>

  <!-- 5. Schedules -->
  <div v-else-if="pluginId === 'schedules'" class="space-y-4">
    <div class="flex items-center justify-between gap-2">
      <p class="text-xs text-ink-secondary">按 Cron 计划定期扫描指定 115 目录，默认「仅生成预览方案」确保安全。</p>
      <button class="shrink-0 h-9 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="addSchedule">+ 新建计划</button>
    </div>
    <div v-if="!schedules.length" class="py-6 text-center text-xs text-ink-muted border border-dashed border-subtle rounded-xl">暂无定时归档计划</div>
    <div v-for="(sc, i) in schedules" :key="sc.id || i" class="p-3.5 rounded-xl border border-subtle space-y-2.5">
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-2 flex-1 min-w-0 text-xs font-semibold">
          <input type="checkbox" v-model="sc.enabled" class="w-4 h-4 accent-blue-600 shrink-0" />
          <input v-model="sc.name" class="flex-1 min-w-0 h-8 px-2 rounded-lg border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent text-xs font-semibold" />
        </div>
        <button class="text-xs text-rose-500 font-semibold" @click="removeSchedule(i)">删除</button>
      </div>
      <div class="grid grid-cols-1 md:grid-cols-3 gap-2 text-xs">
        <input v-model="sc.cron_expr" placeholder="Cron（如 0 3 * * *）" class="h-9 px-2.5 rounded-lg font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
        <div class="flex gap-1">
          <input v-model="sc.target_cid" placeholder="源目录 CID" class="flex-1 min-w-0 h-9 px-2.5 rounded-lg font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
          <button class="shrink-0 px-2 rounded-lg border border-subtle bg-surface hover:border-strong font-semibold" @click="pickScheduleTarget(i)">选目录</button>
        </div>
        <select v-model="sc.policy" class="h-9 px-2.5 rounded-lg border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent">
          <option value="plan_only">仅扫描预览（推荐）</option>
          <option value="auto_safe_only">自动安全执行（≤50项）</option>
        </select>
      </div>
    </div>
  </div>

  <!-- 6. Folding -->
  <div v-else-if="pluginId === 'folding'" class="space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="folding.enabled" />
      <span>启用日期目录自动折叠（将过期 `YYYY-MM-DD` 目录收纳进历史归档）</span>
    </label>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">保留最近几天不折叠</label>
        <input v-model.number="folding.keep_days" type="number" min="1" max="365" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">归档收纳目录名</label>
        <input v-model="folding.archive_title" placeholder="历史归档" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div>
      <label class="block text-xs font-semibold text-ink-secondary mb-1.5">作用父目录</label>
      <div class="flex gap-2">
        <input v-model="folding.parent_cid" placeholder="选择需要整理日期壳的父目录 CID" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
        <button class="shrink-0 h-10 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="pickFoldingParent">选目录</button>
      </div>
      <div v-if="folding.parent_name" class="text-xs text-ink-muted mt-1">当前目录：{{ folding.parent_name }}</div>
    </div>
    <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
      <input type="checkbox" v-model="folding.clean_empty" class="w-4 h-4 accent-blue-600" />
      <span>归档完成后自动清理遗留的空日期外壳目录</span>
    </label>
    <div class="flex items-center gap-2">
      <button :disabled="foldingRunning" class="h-9 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold disabled:opacity-50" @click="runFoldingNow">{{ foldingRunning ? '执行中...' : '立即执行一次折叠' }}</button>
    </div>
  </div>

  <!-- 7. AI Helper -->
  <div v-else-if="pluginId === 'ai'" class="space-y-4">
    <p class="text-xs text-ink-secondary leading-relaxed">
      Loom 使用无密码脱敏编码（<code>LOOM1:</code>）导出目录清单，你可以将清单交给任意外部 AI 按 <code>loom-plans/PROMPT.md</code> 生成整理方案，再推送到 Git 仓库或直接导入工作台预览微调。
    </p>
    <div class="grid grid-cols-1 md:grid-cols-3 gap-2.5">
      <input v-model="gitPlanCfg.repo" placeholder="GitHub 仓库（如 zaiwuli/loom-plans）" class="h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      <input v-model="gitPlanCfg.branch" placeholder="分支（main）" class="h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      <input v-model="gitPlanCfg.plans_dir" placeholder="方案目录（plans）" class="h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <input v-model="gitPlanCfg.token" type="password" :placeholder="gitPlanCfg.has_token ? '已加密保存只读 Token（留空保持不变）' : '私有仓库只读 Token（公开库留空）'" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    <div class="flex items-center gap-2 flex-wrap">
      <button class="h-10 px-4 rounded-xl border border-indigo-200 dark:border-indigo-800 text-indigo-600 dark:text-indigo-300 text-sm font-semibold" @click="emit('jump-workbench')">前往工作台使用 AI 方案 →</button>
    </div>
  </div>

  <!-- 8. Telegram -->
  <div v-else-if="pluginId === 'telegram'" class="space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="tg.enabled" />
      <span>启用 Telegram 机器人推送通知</span>
    </label>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">Bot Token（AES-256-GCM 加密保存）</label>
        <input v-model="tg.bot_token" type="password" :placeholder="tg.has_token ? '已加密保存（留空保持不变，输入则更新）' : '123456:ABC-DEF...'" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">Chat ID</label>
        <input v-model="tg.chat_id" placeholder="个人或群组会话 ID" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">API 反代地址（可选，国内 NAS 推荐）</label>
        <input v-model="tg.api_base" placeholder="留空直连官方，或填 https://tg-proxy.example.com" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">HTTP / SOCKS5 代理（可选）</label>
        <input v-model="tg.proxy_url" placeholder="如 http://192.168.1.2:7890 或 socks5://..." class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div class="flex items-center gap-4 flex-wrap text-xs">
      <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="tg.notify_done" class="w-4 h-4 accent-blue-600" /> 离线/解压完成</label>
      <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="tg.notify_failed" class="w-4 h-4 accent-blue-600" /> 任务失败告警</label>
      <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="tg.notify_archive" class="w-4 h-4 accent-blue-600" /> 归档完成汇总</label>
      <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="tg.bot_menu" class="w-4 h-4 accent-blue-600" /> 启用机器人快捷指令菜单</label>
    </div>
    <div class="flex items-center gap-2">
      <button :disabled="testing" class="h-10 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold disabled:opacity-50" @click="testTelegram">{{ testing ? '发送中...' : '发送测试消息' }}</button>
    </div>
  </div>

  <!-- 9. Webhook -->
  <div v-else-if="pluginId === 'webhook'" class="space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="wh.enabled" />
      <span>启用 Webhook 通用回调通知</span>
    </label>
    <div class="grid grid-cols-1 md:grid-cols-3 gap-3">
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">推送渠道模板</label>
        <select v-model="wh.preset" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent">
          <option value="bark">Bark (iOS 推送)</option>
          <option value="wecom">企业微信机器人</option>
          <option value="feishu">飞书自定义机器人</option>
          <option value="custom">通用 JSON POST</option>
        </select>
      </div>
      <div class="md:col-span-2">
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">回调 URL</label>
        <input v-model="wh.url" placeholder="https://api.day.app/<your_key>/ 或企微/飞书 Webhook URL" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </div>
    <div>
      <label class="block text-xs font-semibold text-ink-secondary mb-1.5">回调密钥（可选，通过 X-Webhook-Secret 请求头发送）</label>
      <input v-model="wh.secret" type="password" :placeholder="wh.has_secret ? '已加密保存（留空保持不变）' : '可选签名密钥'" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <div class="flex items-center gap-4 flex-wrap text-xs">
      <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="wh.notify_done" class="w-4 h-4 accent-blue-600" /> 任务完成</label>
      <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="wh.notify_failed" class="w-4 h-4 accent-blue-600" /> 异常失败</label>
      <label class="flex items-center gap-1.5 cursor-pointer"><input type="checkbox" v-model="wh.notify_archive" class="w-4 h-4 accent-blue-600" /> 归档完成</label>
    </div>
    <div class="flex items-center gap-2">
      <button :disabled="testing" class="h-10 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold disabled:opacity-50" @click="testWebhook">{{ testing ? '测试中...' : '发送测试通知' }}</button>
    </div>
  </div>

  <!-- 10. Bark Trigger -->
  <div v-else-if="pluginId === 'bark_trigger'" class="space-y-4">
    <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
      <ToggleSwitch v-model="bark.enabled" />
      <span>启用 Bark 通知反向联动触发（90 秒合并窗口防抖扫描解压）</span>
    </label>
    <div class="rounded-xl bg-subtle/60 border border-subtle p-3.5 space-y-2">
      <div class="flex items-center justify-between gap-2 text-xs">
        <span class="font-semibold text-ink-secondary">Loom 专属 Bark 接收地址（填到外部脚本/115 监控工具的 Bark 推送处）</span>
        <button class="text-accent hover:underline font-semibold shrink-0" @click="copyVal(barkEndpointURL(), '已复制 Bark 接收地址')">复制地址</button>
      </div>
      <code class="block text-xs font-mono break-all bg-surface px-2.5 py-2 rounded-lg border border-subtle text-ink">{{ barkEndpointURL() }}</code>
      <div class="flex items-center gap-2">
        <input v-model="bark.device_key" placeholder="自定义 Device Key" class="flex-1 min-w-0 h-9 px-3 rounded-lg text-xs font-mono border border-subtle bg-surface focus:outline-none focus:border-accent" />
        <button class="shrink-0 h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="resetBarkKey">随机重置 Key</button>
      </div>
    </div>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">合并防抖窗口（秒，默认 90 秒）</label>
        <input v-model.number="bark.window_sec" type="number" min="10" max="600" class="w-full h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
      <div>
        <label class="block text-xs font-semibold text-ink-secondary mb-1.5">触发后扫描的 115 目录（留空默认扫「离线下载」）</label>
        <div class="flex gap-2">
          <input v-model="bark.scan_cid" placeholder="留空默认离线下载目录" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
          <button class="shrink-0 h-10 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="pickBarkScanDir">选目录</button>
        </div>
        <div v-if="bark.scan_name" class="text-xs text-ink-muted mt-1">当前目录：{{ bark.scan_name }}</div>
      </div>
    </div>
    <div>
      <label class="block text-xs font-semibold text-ink-secondary mb-1.5">Bark 路径前缀（留空保存时自动按所选目录反查 115 真实路径；未命中前缀的通知将跳过防风控）</label>
      <input v-model="bark.bark_prefix" placeholder="例如 /离线下载 或 /115/离线下载（留空自动填充）" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <label class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
      <ToggleSwitch v-model="bark.auto_extract" />
      <span>窗口到期定向刷新发现压缩包时，自动提交 115 云端解压到「解压输出/YYYY-MM-DD/」</span>
    </label>
    <div>
      <label class="block text-xs font-semibold text-ink-secondary mb-1.5">透传转发至真实 Bark 地址（可选，收到后同步转发到你手机）</label>
      <input v-model="bark.forward_url" placeholder="https://api.day.app/<你自己的真实Key>" class="w-full h-10 px-3 rounded-xl text-sm font-mono border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
    </div>
    <div class="flex items-center justify-between gap-2 flex-wrap pt-1">
      <button :disabled="testing" class="h-9 px-4 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold disabled:opacity-50" @click="testBarkTrigger">{{ testing ? '发送中...' : '模拟收到一条 Bark 信号' }}</button>
      <span v-if="barkMeta.last_summary" class="text-xs text-ink-muted">{{ barkMeta.last_summary }}</span>
    </div>
  </div>

  <!-- 10. API Tokens -->
  <div v-else-if="pluginId === 'api'" class="space-y-4">
    <p class="text-xs text-ink-secondary">生成独立访问令牌用于 iOS 快捷指令、浏览器扩展或 NAS 自动化脚本向 Loom 提交离线任务。</p>
    <div class="flex gap-2">
      <input v-model="newTokenName" placeholder="令牌备注名（如 iPhone 快捷指令）" class="flex-1 min-w-0 h-10 px-3 rounded-xl text-sm border border-subtle bg-subtle/60 focus:bg-surface focus:outline-none focus:border-accent" />
      <button :disabled="saving" class="shrink-0 h-10 px-4 rounded-xl bg-accent text-white text-xs font-semibold disabled:opacity-50" @click="createToken">生成新令牌</button>
    </div>
    <div v-if="createdPlainToken" class="p-3.5 rounded-xl bg-emerald-50 dark:bg-emerald-950/40 border border-emerald-200 dark:border-emerald-800 space-y-2">
      <div class="text-xs font-semibold text-emerald-700 dark:text-emerald-300">新令牌仅显示这一次，请立即复制保存：</div>
      <div class="flex items-center gap-2">
        <code class="flex-1 min-w-0 text-xs font-mono break-all bg-surface px-2.5 py-1.5 rounded-lg border border-emerald-200 dark:border-emerald-800">{{ createdPlainToken }}</code>
        <button class="shrink-0 h-8 px-3 rounded-lg bg-emerald-600 text-white text-xs font-semibold" @click="copyVal(createdPlainToken, '已复制新令牌')">复制</button>
      </div>
    </div>
    <div v-if="!tokens.length" class="py-5 text-center text-xs text-ink-muted border border-dashed border-subtle rounded-xl">暂无外部访问令牌</div>
    <div v-else class="space-y-2">
      <div v-for="t in tokens" :key="t.id" class="flex items-center justify-between gap-2 px-3.5 py-2.5 rounded-xl border border-subtle">
        <div>
          <div class="text-sm font-semibold">{{ t.name }}</div>
          <div class="text-xs font-mono text-ink-muted">{{ t.prefix }}</div>
        </div>
        <button class="text-xs text-rose-500 font-semibold" @click="deleteToken(t.id)">吊销</button>
      </div>
    </div>
    <div class="rounded-xl bg-subtle/60 border border-subtle p-3 space-y-2">
      <div class="flex items-center justify-between text-xs font-semibold text-ink-secondary">
        <span>外部提交离线示例（curl / 快捷指令）</span>
        <button class="text-accent hover:underline" @click="copyVal(sampleCurl, '已复制 curl 示例')">复制示例</button>
      </div>
      <pre class="text-[11px] font-mono overflow-x-auto text-ink-secondary">{{ sampleCurl }}</pre>
    </div>
  </div>
</template>

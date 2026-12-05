<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { api } from './api/client'
import FolderPickerModal from './components/FolderPickerModal.vue'

const tab = ref('plugins')
const theme = ref('light')
const health = ref({ version: 'v0.1.0', memory_mb: '--', p115_connected: false, cloud_root_cid: '', ocr_enabled: false })
const plugins = ref([])
const pluginFilter = ref('all')
const pluginQuery = ref('')
const activePlugin = ref(null)
const rules = ref(null)
const p115Form = ref({ cookie: '', cloud_root_cid: '', scan_depth: 3 })
const ocrForm = ref({ enabled: false, endpoint: 'http://loom-ocr:8080' })
const ocrPingStatus = ref('')
const previewInput = ref('')
const previewOutput = ref('')
const logs = ref([])
const tasks = ref([])
const magnetText = ref('')
const magnetTargetCid = ref('')
const submittingMagnet = ref(false)
const busyTaskIds = ref({})
const unpackForm = ref({ split_photo_set: false, keep_original_archive: true, passwords: [] })
const passwordLines = ref('')
const stripPrefixLines = ref('')
const wbScanCid = ref('')
const wbOutputCid = ref('')
const wbItems = ref([])
const wbScanning = ref(false)
const wbExecuting = ref(false)
const extractingPickcode = ref('')
let taskReqSeq = 0
let taskRefreshTimer = null
const toastMsg = ref('')
const pickerOpen = ref(false)
const pickerTarget = ref(null)

let sse = null
let localLogSeq = 1

function showToast(msg) {
  toastMsg.value = msg
  setTimeout(() => { if (toastMsg.value === msg) toastMsg.value = '' }, 2600)
}

function toggleTheme() {
  theme.value = theme.value === 'dark' ? 'light' : 'dark'
  document.documentElement.setAttribute('data-theme', theme.value)
  try { localStorage.setItem('loom_theme', theme.value) } catch {}
}

async function loadAll(includeLogs = true) {
  try {
    const reqs = [
      api('/api/v1/health'),
      api('/api/v1/plugins'),
      api('/api/v1/rules'),
      api('/api/v1/settings/p115'),
      api('/api/v1/settings/ocr'),
      api('/api/v1/settings/unpack'),
      api('/api/v1/tasks')
    ]
    if (includeLogs) reqs.push(api('/api/v1/logs'))
    const [h, p, r, p115, ocr, u, t, l] = await Promise.all(reqs)
    health.value = h
    plugins.value = p.plugins || []
    rules.value = r.rules
    p115Form.value = { cookie: '', cloud_root_cid: p115.cloud_root_cid || '', scan_depth: p115.scan_depth || 3 }
    ocrForm.value = { enabled: !!ocr.enabled, endpoint: ocr.endpoint || 'http://loom-ocr:8080' }
    unpackForm.value = { split_photo_set: !!u.split_photo_set, keep_original_archive: u.keep_original_archive !== false, passwords: u.passwords || [] }
    passwordLines.value = (unpackForm.value.passwords || []).join('\n')
    stripPrefixLines.value = (r.rules?.strip_prefixes || []).join('\n')
    tasks.value = t.items || []
    if (includeLogs && l) logs.value = l.items || []
    syncPluginFromHash()
  } catch (e) {
    showToast('加载失败：' + e.message)
  }
}

function syncPluginFromHash() {
  const m = location.hash.match(/^#plugin\/([a-z0-9_]+)$/i)
  if (!m) return
  const found = plugins.value.find((x) => x.id === m[1])
  if (found) activePlugin.value = found
}

const filteredPlugins = computed(() => {
  const q = pluginQuery.value.trim().toLowerCase()
  return plugins.value.filter((p) => {
    if (pluginFilter.value === 'core' && !p.core) return false
    if (!['all', 'core'].includes(pluginFilter.value) && p.category !== pluginFilter.value) return false
    return !q || p.name.toLowerCase().includes(q) || p.desc.toLowerCase().includes(q)
  })
})

function openPlugin(p) {
  activePlugin.value = p
  ocrPingStatus.value = ''
  try { history.pushState({ plugin: p.id }, '', `#plugin/${p.id}`) } catch {}
}
function closePlugin() {
  activePlugin.value = null
  if (location.hash.startsWith('#plugin/')) {
    try { history.replaceState(null, '', location.pathname) } catch {}
  }
}

async function saveP115() {
  try {
    await api('/api/v1/settings/p115', { method: 'PUT', body: p115Form.value })
    showToast('115 网盘连接已保存')
    await loadAll(false)
  } catch (e) { showToast(e.message) }
}

async function saveOCR() {
  try {
    const res = await api('/api/v1/settings/ocr', { method: 'PUT', body: ocrForm.value })
    ocrForm.value = res.ocr || ocrForm.value
    showToast('OCR 服务配置已保存')
    await loadAll(false)
  } catch (e) { showToast(e.message) }
}

async function pingOCR() {
  ocrPingStatus.value = '正在检测连通性...'
  try {
    const res = await api('/api/v1/ocr/ping', { method: 'POST', body: { endpoint: ocrForm.value.endpoint } })
    ocrPingStatus.value = res.ok
      ? `连接正常（模型状态：${res.model_loaded ? '已加载' : '待机按需加载'}）`
      : '返回异常'
  } catch (e) {
    ocrPingStatus.value = '连接失败：' + e.message
  }
}

async function saveUnpack() {
  try {
    const pwds = passwordLines.value.split(/\r?\n/).map(x => x.trim()).filter(Boolean)
    const body = { ...unpackForm.value, passwords: pwds }
    const res = await api('/api/v1/settings/unpack', { method: 'PUT', body })
    unpackForm.value = res.unpack || body
    passwordLines.value = (unpackForm.value.passwords || []).join('\n')
    showToast('解压与密码本配置已保存')
  } catch (e) { showToast(e.message) }
}

async function scanWorkbench() {
  if (wbScanning.value) return
  wbScanning.value = true
  try {
    const res = await api('/api/v1/workbench/scan', { method: 'POST', body: { cid: wbScanCid.value } })
    wbItems.value = res.items || []
    showToast(`扫描完成，共 ${wbItems.value.length} 项`)
  } catch (e) { showToast(e.message) }
  finally { wbScanning.value = false }
}

async function executeWorkbench() {
  const selected = wbItems.value.filter(x => x.selected)
  if (!selected.length || wbExecuting.value) return
  wbExecuting.value = true
  try {
    const res = await api('/api/v1/workbench/execute', {
      method: 'POST',
      body: { source_cid: wbScanCid.value || p115Form.value.cloud_root_cid || '0', output_cid: wbOutputCid.value, items: selected }
    })
    showToast(`归档完成：成功 ${res.succeeded}，失败 ${res.failed}`)
    await scanWorkbench()
  } catch (e) { showToast(e.message) }
  finally { wbExecuting.value = false }
}

async function triggerCloudExtract(item, pwd = '') {
  if (!item.pickcode) { showToast('缺少文件提取码'); return }
  if (extractingPickcode.value) return
  extractingPickcode.value = item.pickcode
  try {
    await api('/api/v1/extract/cloud', {
      method: 'POST',
      body: { pickcode: item.pickcode, output_cid: wbOutputCid.value || item.source_cid || '0', password: pwd }
    })
    showToast(`已提交 115 云端解压：${item.original_name}`)
  } catch (e) {
    if (String(e.message || '').includes('密码') && !pwd) {
      extractingPickcode.value = ''
      const manual = window.prompt(`「${item.original_name}」需要解压密码，请输入：`)
      if (manual && manual.trim()) return triggerCloudExtract(item, manual.trim())
      return
    }
    showToast(e.message)
  } finally {
    extractingPickcode.value = ''
  }
}

async function saveRules() {
  try {
    if (activePlugin.value?.id === 'naming' && rules.value) {
      rules.value.strip_prefixes = stripPrefixLines.value.split(/\r?\n/).map(x => x.trim()).filter(Boolean)
    }
    const res = await api('/api/v1/rules', { method: 'PUT', body: rules.value })
    rules.value = res.rules
    showToast('规则配置已保存')
  } catch (e) { showToast(e.message) }
}

async function refreshTasks() {
  const seq = ++taskReqSeq
  try {
    const res = await api('/api/v1/tasks')
    if (seq === taskReqSeq) tasks.value = res.items || []
  } catch {}
}

function scheduleRefreshTasks() {
  if (taskRefreshTimer) clearTimeout(taskRefreshTimer)
  taskRefreshTimer = setTimeout(() => {
    taskRefreshTimer = null
    refreshTasks()
  }, 200)
}

async function submitMagnets() {
  if (!magnetText.value.trim() || submittingMagnet.value) return
  submittingMagnet.value = true
  try {
    const res = await api('/api/v1/tasks/magnet', {
      method: 'POST',
      body: { text: magnetText.value, target_cid: magnetTargetCid.value }
    })
    magnetText.value = ''
    showToast(`已导入 ${res.created} 条（提交 115：${res.submitted}，去重跳过：${res.skipped}）`)
    await refreshTasks()
  } catch (e) {
    showToast(e.message)
  } finally {
    submittingMagnet.value = false
  }
}

async function resumeTask(id) {
  if (busyTaskIds.value[id]) return
  busyTaskIds.value = { ...busyTaskIds.value, [id]: true }
  try {
    await api(`/api/v1/tasks/${id}/resume`, { method: 'POST' })
    showToast(`任务 #${id} 已续跑提交`)
    await refreshTasks()
  } catch (e) { showToast(e.message) }
  finally {
    const next = { ...busyTaskIds.value }
    delete next[id]
    busyTaskIds.value = next
  }
}

async function cancelTask(id) {
  if (busyTaskIds.value[id]) return
  busyTaskIds.value = { ...busyTaskIds.value, [id]: true }
  try {
    await api(`/api/v1/tasks/${id}/cancel`, { method: 'POST' })
    showToast(`任务 #${id} 已取消`)
    await refreshTasks()
  } catch (e) { showToast(e.message) }
  finally {
    const next = { ...busyTaskIds.value }
    delete next[id]
    busyTaskIds.value = next
  }
}

async function runRulePreview() {
  if (!previewInput.value.trim()) {
    previewOutput.value = ''
    return
  }
  try {
    const res = await api('/api/v1/rules/preview', {
      method: 'POST',
      body: { name: previewInput.value, rules: rules.value }
    })
    previewOutput.value = res.cleaned ?? ''
  } catch (e) { showToast('预览失败：' + e.message) }
}

function openPicker(cb) {
  pickerTarget.value = cb
  pickerOpen.value = true
}
function onPicked(folder) {
  if (typeof pickerTarget.value === 'function') pickerTarget.value(folder)
}

function onKeydown(e) {
  if (e.key === 'Escape' && activePlugin.value && !pickerOpen.value) closePlugin()
}
function onPopstate() {
  if (location.hash.startsWith('#plugin/')) {
    syncPluginFromHash()
  } else if (activePlugin.value) {
    activePlugin.value = null
  }
}

onMounted(() => {
  try {
    const saved = localStorage.getItem('loom_theme')
    if (saved === 'dark' || saved === 'light') {
      theme.value = saved
      document.documentElement.setAttribute('data-theme', saved)
    }
  } catch {}
  loadAll(true)
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('popstate', onPopstate)
  sse = new EventSource('/api/v1/events')
  sse.onmessage = (ev) => {
    try {
      const data = JSON.parse(ev.data)
      if (data.type === 'task_updated') scheduleRefreshTasks()
      if (data.message) {
        logs.value.unshift({
          id: `sse-${Date.now()}-${localLogSeq++}`,
          topic: data.topic || 'event',
          message: data.message,
          created_at: data.at
        })
        if (logs.value.length > 200) logs.value.length = 200
      }
    } catch {}
  }
})
onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('popstate', onPopstate)
  if (taskRefreshTimer) clearTimeout(taskRefreshTimer)
  if (sse) sse.close()
})
</script>

<template>
  <div class="min-h-screen flex bg-slate-50 dark:bg-slate-950">
    <!-- Unified Single-App Sidebar (Desktop) -->
    <aside class="hidden md:flex flex-col w-60 shrink-0 border-r border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-4 gap-5 sticky top-0 h-screen">
      <div class="flex items-center gap-3 px-2">
        <div class="w-9 h-9 rounded-xl bg-gradient-to-br from-accent to-blue-400 text-white font-extrabold flex items-center justify-center shadow-md">L</div>
        <div>
          <div class="font-bold text-base leading-tight">Loom</div>
          <div class="text-xs text-slate-400">{{ health.version }}</div>
        </div>
      </div>

      <nav class="space-y-1 flex-1">
        <div class="px-3 pt-1 pb-1 text-[11px] font-bold uppercase tracking-wider text-slate-400">工作台</div>
        <button v-for="item in [
          { id: 'tasks', label: '任务中心' },
          { id: 'workbench', label: '整理工作台' },
          { id: 'plugins', label: '插件中心' },
          { id: 'logs', label: '运行日志' }
        ]" :key="item.id"
          class="w-full flex items-center justify-between px-3.5 py-2.5 rounded-xl text-sm font-medium transition"
          :class="tab === item.id ? 'bg-accent text-white font-semibold shadow-md shadow-accent/25' : 'text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800'"
          @click="tab = item.id; closePlugin()">
          <span>{{ item.label }}</span>
        </button>
      </nav>

      <div class="pt-3 border-t border-slate-200 dark:border-slate-800 flex items-center justify-between text-xs text-slate-500 px-2">
        <span class="flex items-center gap-1.5">
          <span class="w-2 h-2 rounded-full" :class="health.p115_connected ? 'bg-emerald-500' : 'bg-amber-400'"></span>
          {{ health.p115_connected ? '115 在线' : '115 未连接' }}
        </span>
        <span class="font-mono font-semibold text-accent">{{ health.memory_mb }} MB</span>
      </div>
    </aside>

    <!-- Main Column -->
    <div class="flex-1 min-w-0 flex flex-col pb-20 md:pb-0">
      <header class="h-14 px-5 bg-white/90 dark:bg-slate-900/90 backdrop-blur border-b border-slate-200 dark:border-slate-800 sticky top-0 z-20 flex items-center justify-between">
        <h1 class="font-bold text-base">{{ activePlugin ? activePlugin.name : ({ tasks: '任务中心', workbench: '整理工作台', plugins: '插件中心', logs: '运行日志' }[tab]) }}</h1>
        <div class="flex items-center gap-2">
          <button class="px-3 py-1.5 text-xs font-semibold rounded-lg border border-slate-200 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800" @click="toggleTheme">
            {{ theme === 'dark' ? '浅色' : '深色' }}
          </button>
        </div>
      </header>

      <!-- Full-Page Plugin Detail Sheet -->
      <div v-if="activePlugin" class="flex-1 flex flex-col">
        <div class="bg-white dark:bg-slate-900 border-b border-slate-200 dark:border-slate-800 px-5 py-3">
          <div class="max-w-5xl mx-auto flex items-center justify-between gap-3 flex-wrap">
            <div class="flex items-center gap-3">
              <button class="h-9 px-3.5 rounded-lg border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="closePlugin">← 返回插件中心</button>
              <span class="font-bold text-base">{{ activePlugin.name }}</span>
            </div>
            <div class="flex items-center gap-2.5">
              <button v-if="activePlugin.id === 'cloud115'" class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="saveP115">保存连接</button>
              <button v-else-if="activePlugin.id === 'ocr'" class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="saveOCR">保存配置</button>
              <button v-else-if="['unpack','passwords'].includes(activePlugin.id)" class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="saveUnpack">保存策略</button>
              <button v-else-if="rules && ['storage','regex_rules','naming','categories'].includes(activePlugin.id)"
                      class="h-9 px-4 rounded-lg bg-accent text-white text-sm font-semibold hover:bg-accent-hover" @click="saveRules">保存规则</button>
            </div>
          </div>
        </div>

        <main class="max-w-5xl w-full mx-auto p-5 space-y-5">
          <!-- 115 Connection Plugin -->
          <div v-if="activePlugin.id === 'cloud115'" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 space-y-4">
            <div>
              <label class="block text-sm font-semibold mb-1.5">115 Cookie</label>
              <input v-model="p115Form.cookie" type="password" placeholder="粘贴完整 Cookie（留空保持不变，服务端 AES-256-GCM 加密存储）" class="w-full h-10 px-3.5 rounded-xl border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
            </div>
            <div>
              <label class="block text-sm font-semibold mb-1.5">云根目录 CID</label>
              <div class="flex gap-2">
                <input v-model="p115Form.cloud_root_cid" placeholder="填 0 表示 115 网盘根目录" class="flex-1 h-10 px-3.5 rounded-xl border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <button class="h-10 px-4 rounded-xl border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800"
                        @click="openPicker(f => p115Form.cloud_root_cid = f.cid)">浏览网盘</button>
              </div>
            </div>
          </div>

          <!-- Standalone OCR Sidecar Plugin -->
          <div v-else-if="activePlugin.id === 'ocr'" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 space-y-4">
            <label class="flex items-center gap-2.5 text-sm font-semibold cursor-pointer">
              <input type="checkbox" v-model="ocrForm.enabled" class="w-4 h-4 accent-blue-600" />
              <span>启用独立 OCR 服务（容器未启动时自动静默跳过）</span>
            </label>
            <div>
              <label class="block text-sm font-semibold mb-1.5">OCR 服务地址</label>
              <div class="flex gap-2">
                <input v-model="ocrForm.endpoint" placeholder="http://loom-ocr:8080" class="flex-1 h-10 px-3.5 rounded-xl border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 font-mono text-sm" />
                <button class="h-10 px-4 rounded-xl border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="pingOCR">检测连接</button>
              </div>
              <p v-if="ocrPingStatus" class="mt-2 text-xs font-medium" :class="ocrPingStatus.startsWith('连接正常') ? 'text-emerald-600' : 'text-amber-600'">{{ ocrPingStatus }}</p>
            </div>
            <p class="text-xs text-slate-500 leading-relaxed">
              需要识别图片密码时，在宿主机执行 <code class="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800">docker compose --profile ocr up -d</code> 即可按需启动独立 <code class="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800">loom-ocr</code> 容器。
            </p>
          </div>

          <!-- Default Output Library Plugin -->
          <div v-else-if="activePlugin.id === 'storage' && rules" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 space-y-4">
            <div>
              <label class="block text-sm font-semibold mb-1.5">全局默认成品输出目录 CID</label>
              <div class="flex gap-2">
                <input v-model="rules.default_output_root_cid" placeholder="留空表示在源目录原地整理" class="flex-1 h-10 px-3.5 rounded-xl border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <button class="h-10 px-4 rounded-xl border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800"
                        @click="openPicker(f => rules.default_output_root_cid = f.cid)">浏览网盘</button>
              </div>
            </div>
          </div>

          <!-- Editable Regex Rules Plugin with Live Preview -->
          <div v-else-if="activePlugin.id === 'regex_rules' && rules" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 space-y-4">
            <div class="p-4 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700 space-y-2.5">
              <div class="text-xs font-semibold text-slate-500">实时试跑清洗规则</div>
              <div class="flex gap-2">
                <input v-model="previewInput" placeholder="输入测试文件名，例如 [xx资源站]2025.08.01_示例.mp4" class="flex-1 h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 text-sm" @keyup.enter="runRulePreview" />
                <button class="h-9 px-3.5 rounded-lg bg-accent text-white text-xs font-semibold hover:bg-accent-hover" @click="runRulePreview">试跑</button>
              </div>
              <div v-if="previewOutput" class="text-xs font-mono text-emerald-600 dark:text-emerald-400">清洗结果：{{ previewOutput }}</div>
            </div>

            <div class="flex items-center justify-between">
              <p class="text-sm text-slate-500">默认正则可自由修改、停用或删除。</p>
              <button class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold"
                      @click="rules.clean_options.regex_rules.push({ id: 'rx_' + Date.now(), name: '', pattern: '', mode: 'strip', enabled: true })">+ 新增正则</button>
            </div>
            <div v-for="(rx, idx) in rules.clean_options.regex_rules" :key="rx.id || idx" class="p-4 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700 space-y-2.5">
              <div class="flex items-center gap-2 flex-wrap">
                <input type="checkbox" v-model="rx.enabled" />
                <input v-model="rx.name" placeholder="规则名称" class="flex-1 min-w-[140px] h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <select v-model="rx.mode" class="h-9 px-2.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950">
                  <option value="strip">清除匹配片段</option>
                  <option value="meaningless">判定无意义主名</option>
                </select>
                <button class="h-9 px-3 rounded-lg text-xs font-semibold text-rose-600 border border-rose-200 hover:bg-rose-50" @click="rules.clean_options.regex_rules.splice(idx, 1)">删除</button>
              </div>
              <input v-model="rx.pattern" placeholder="Go 正则表达式" class="w-full h-9 px-3 rounded-lg font-mono text-xs border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
            </div>
          </div>

          <!-- Unpack & PhotoSet Policy Plugin -->
          <div v-else-if="activePlugin.id === 'unpack'" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 space-y-4">
            <label class="flex items-center gap-2.5 text-sm font-semibold cursor-pointer">
              <input type="checkbox" v-model="unpackForm.keep_original_archive" class="w-4 h-4 accent-blue-600" />
              <span>解压后保留原始压缩包（关闭则归档成功后自动清理原包）</span>
            </label>
            <label class="flex items-center gap-2.5 text-sm font-semibold cursor-pointer">
              <input type="checkbox" v-model="unpackForm.split_photo_set" class="w-4 h-4 accent-blue-600" />
              <span>拆分写真套包中的图片与视频（默认关闭：整包原子归档保留上下文）</span>
            </label>
          </div>

          <!-- Password Book Plugin -->
          <div v-else-if="activePlugin.id === 'passwords'" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 space-y-3">
            <label class="block text-sm font-semibold">解压密码候选库（每行一个）</label>
            <textarea v-model="passwordLines" rows="6" placeholder="每行填写一个常用解压密码，云端解压最多试前 3 个，超过自动转本地 7zzs" class="w-full p-3 rounded-xl font-mono text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950"></textarea>
          </div>

          <!-- Naming Clean Dictionary Plugin -->
          <div v-else-if="activePlugin.id === 'naming' && rules" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 space-y-4">
            <label class="block text-sm font-semibold">冗余前缀/水印清理词库（每行一个）</label>
            <textarea v-model="stripPrefixLines" rows="6" placeholder="每行一个要移除的前缀词或站点标签" class="w-full p-3 rounded-xl text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950"></textarea>
          </div>

          <!-- Categories Plugin -->
          <div v-else-if="activePlugin.id === 'categories' && rules" class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 space-y-3">
            <div v-for="(cat, idx) in rules.categories" :key="cat.id || idx" class="p-4 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700 space-y-2">
              <div class="flex items-center gap-2 flex-wrap">
                <input type="checkbox" v-model="cat.enabled" />
                <input v-model="cat.name" placeholder="分类名称" class="w-36 h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 text-sm font-semibold" />
                <input v-model="cat.target_path" placeholder="目标子目录路径（如 电影/4K）" class="flex-1 min-w-[160px] h-9 px-3 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 text-sm" />
              </div>
              <input :value="(cat.keywords || []).join(', ')" @change="cat.keywords = $event.target.value.split(/[,，]/).map(x => x.trim()).filter(Boolean)" placeholder="命中关键词（逗号分隔）" class="w-full h-9 px-3 rounded-lg text-xs border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
            </div>
          </div>

          <div v-else class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-6 text-sm text-slate-500">
            「{{ activePlugin.name }}」模块已在 Loom 插件体系中注册就绪，后续模块表单正在逐步迁入。
          </div>
        </main>
      </div>

      <!-- Main Tab Views -->
      <main v-else class="max-w-6xl w-full mx-auto p-5 space-y-5">
        <!-- Plugin Center -->
        <template v-if="tab === 'plugins'">
          <div class="flex items-center justify-between gap-3 flex-wrap">
            <div class="flex flex-wrap gap-1.5">
              <button v-for="f in [
                { k: 'all', l: `全部插件 (${plugins.length})` },
                { k: 'core', l: '常用必配' },
                { k: 'storage', l: '存储与连接' },
                { k: 'ingest', l: '采集与解压' },
                { k: 'archive', l: '整理与归档' },
                { k: 'notify', l: '通知与接入' }
              ]" :key="f.k"
                class="h-8 px-3.5 rounded-full text-xs font-semibold border transition"
                :class="pluginFilter === f.k ? 'bg-accent border-accent text-white' : 'bg-white dark:bg-slate-900 border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300'"
                @click="pluginFilter = f.k">{{ f.l }}</button>
            </div>
            <input v-model="pluginQuery" placeholder="搜索插件..." class="w-full sm:w-60 h-9 px-3.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 outline-none focus:border-accent" />
          </div>

          <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3.5">
            <div v-for="p in filteredPlugins" :key="p.id"
                 class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-4 flex flex-col gap-3 cursor-pointer hover:border-accent hover:shadow-md transition"
                 @click="openPlugin(p)">
              <div class="flex items-start justify-between gap-2">
                <h3 class="font-bold text-sm">{{ p.name }}</h3>
                <span v-if="p.core" class="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-accent/10 text-accent">必配</span>
              </div>
              <p class="text-xs text-slate-500 dark:text-slate-400 leading-relaxed flex-1">{{ p.desc }}</p>
              <div class="pt-2.5 border-t border-slate-100 dark:border-slate-800 flex items-center justify-between text-xs">
                <span class="text-slate-400">{{ p.category }}</span>
                <span class="font-semibold text-accent">配置 →</span>
              </div>
            </div>
          </div>
        </template>

        <!-- Logs View (Live SSE) -->
        <template v-else-if="tab === 'logs'">
          <div class="rounded-2xl bg-slate-950 text-slate-200 p-4 font-mono text-xs space-y-1.5 max-h-[70vh] overflow-y-auto">
            <div v-if="!logs.length" class="text-slate-500 py-8 text-center">暂无运行日志（已连接 SSE 实时流）</div>
            <div v-for="l in logs" :key="l.id" class="flex gap-2">
              <span class="text-slate-500">[{{ new Date((l.created_at || 0) * 1000).toLocaleTimeString() }}]</span>
              <span class="text-blue-400">[{{ l.topic }}]</span>
              <span>{{ l.message }}</span>
            </div>
          </div>
        </template>

        <!-- Task Center -->
        <template v-else-if="tab === 'tasks'">
          <div class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 space-y-3.5">
            <div class="flex items-center justify-between gap-2 flex-wrap">
              <h2 class="font-bold text-sm">导入磁链 / 下载链接（自动按 InfoHash 去重）</h2>
              <div class="flex items-center gap-2">
                <input v-model="magnetTargetCid" placeholder="目标目录 CID（留空用默认根目录）" class="w-56 h-8 px-3 rounded-lg text-xs border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <button class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="openPicker(f => magnetTargetCid = f.cid)">选目录</button>
              </div>
            </div>
            <textarea v-model="magnetText" rows="3" placeholder="粘贴一条或多条 magnet:? / ed2k:// / http(s):// 链接（支持整段文本自动提取）" class="w-full p-3 rounded-xl text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 outline-none focus:border-accent"></textarea>
            <div class="flex items-center justify-between">
              <span class="text-xs text-slate-400">支持批量粘贴，重复磁链自动跳过</span>
              <button :disabled="submittingMagnet || !magnetText.trim()" class="h-9 px-4 rounded-xl bg-accent text-white text-sm font-semibold hover:bg-accent-hover disabled:opacity-50" @click="submitMagnets">
                {{ submittingMagnet ? '提交中...' : '提交离线任务' }}
              </button>
            </div>
          </div>

          <div class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 overflow-hidden">
            <div class="px-5 py-3.5 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <span class="font-bold text-sm">任务队列 ({{ tasks.length }})</span>
              <button class="text-xs font-semibold text-accent hover:underline" @click="refreshTasks">刷新</button>
            </div>
            <div v-if="!tasks.length" class="p-10 text-center text-sm text-slate-400">暂无任务，在上方粘贴磁链即可开始</div>
            <div v-else class="divide-y divide-slate-100 dark:divide-slate-800">
              <div v-for="t in tasks" :key="t.id" class="px-5 py-3.5 flex items-center justify-between gap-3 flex-wrap">
                <div class="min-w-0 flex-1 space-y-1">
                  <div class="flex items-center gap-2">
                    <span class="px-2 py-0.5 rounded-full text-[11px] font-semibold"
                          :class="{
                            'bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300': t.status === 'running' || t.status === 'queued',
                            'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300': t.status === 'paused',
                            'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300': t.status === 'done',
                            'bg-rose-100 text-rose-700 dark:bg-rose-900/40 dark:text-rose-300': t.status === 'failed',
                            'bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400': t.status === 'canceled'
                          }">{{ t.status }}</span>
                    <span class="font-semibold text-sm truncate">{{ t.title }}</span>
                  </div>
                  <div class="text-xs text-slate-500 truncate">{{ t.detail }}</div>
                </div>
                <div class="flex items-center gap-2 shrink-0">
                  <button v-if="t.status === 'paused' || t.status === 'failed'" :disabled="!!busyTaskIds[t.id]" class="h-8 px-3 rounded-lg bg-accent text-white text-xs font-semibold hover:bg-accent-hover disabled:opacity-50" @click="resumeTask(t.id)">续跑</button>
                  <button v-if="t.status !== 'canceled' && t.status !== 'done'" :disabled="!!busyTaskIds[t.id]" class="h-8 px-3 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-semibold text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-50" @click="cancelTask(t.id)">取消</button>
                </div>
              </div>
            </div>
          </div>
        </template>

        <!-- Interactive Organizer Workbench -->
        <template v-else>
          <div class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 p-5 space-y-3.5">
            <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div class="flex gap-2">
                <input v-model="wbScanCid" placeholder="待整理源目录 CID（留空用 115 根目录）" class="flex-1 h-9 px-3 rounded-xl text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <button class="h-9 px-3 rounded-xl border border-slate-200 dark:border-slate-700 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="openPicker(f => wbScanCid = f.cid)">选源目录</button>
              </div>
              <div class="flex gap-2">
                <input v-model="wbOutputCid" placeholder="目标成品库 CID（留空用默认成品库或原地重命名）" class="flex-1 h-9 px-3 rounded-xl text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                <button class="h-9 px-3 rounded-xl border border-slate-200 dark:border-slate-700 text-xs font-semibold hover:bg-slate-100 dark:hover:bg-slate-800" @click="openPicker(f => wbOutputCid = f.cid)">选成品库</button>
              </div>
            </div>
            <div class="flex items-center justify-between gap-2 flex-wrap">
              <span class="text-xs text-slate-500">支持原盘/图集/写真套包原子保护与 UTF-8 200 字节安全命名</span>
              <div class="flex gap-2">
                <button :disabled="wbScanning" class="h-9 px-4 rounded-xl border border-slate-200 dark:border-slate-700 text-sm font-semibold hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-50" @click="scanWorkbench">
                  {{ wbScanning ? '扫描中...' : '扫描预览' }}
                </button>
                <button :disabled="wbExecuting || !wbItems.some(x => x.selected)" class="h-9 px-4 rounded-xl bg-accent text-white text-sm font-semibold hover:bg-accent-hover disabled:opacity-50" @click="executeWorkbench">
                  {{ wbExecuting ? '执行中...' : '执行安全归档' }}
                </button>
              </div>
            </div>
          </div>

          <div class="rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 overflow-hidden">
            <div class="px-5 py-3 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between text-sm font-bold">
              <span>预览方案 ({{ wbItems.filter(x => x.selected).length }} / {{ wbItems.length }})</span>
            </div>
            <div v-if="!wbItems.length" class="p-10 text-center text-sm text-slate-400">选择 115 目录后点击「扫描预览」生成安全归档方案</div>
            <div v-else class="divide-y divide-slate-100 dark:divide-slate-800">
              <div v-for="(it, idx) in wbItems" :key="(it.fid || it.cid || idx)" class="px-5 py-3.5 flex items-start gap-3">
                <input type="checkbox" v-model="it.selected" class="mt-1.5 w-4 h-4 accent-blue-600" />
                <div class="flex-1 min-w-0 space-y-1.5">
                  <div class="flex items-center gap-2 flex-wrap">
                    <span class="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300">{{ it.bundle_kind }}</span>
                    <span v-if="it.atomic" class="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300">原子保护</span>
                    <span class="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300">{{ it.category }}</span>
                    <span class="text-xs text-slate-400 truncate">{{ it.original_name }}</span>
                  </div>
                  <input v-model="it.proposed_name" class="w-full h-8 px-2.5 rounded-lg text-xs font-mono border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950" />
                  <div class="flex items-center justify-between gap-2 text-xs text-slate-500">
                    <span class="truncate">{{ it.reason }}</span>
                    <button v-if="it.extract_route === 'cloud_115' && it.pickcode" :disabled="!!extractingPickcode" class="shrink-0 px-2.5 py-1 rounded-lg bg-indigo-50 dark:bg-indigo-900/30 text-indigo-600 dark:text-indigo-300 font-semibold hover:bg-indigo-100 disabled:opacity-50" @click="triggerCloudExtract(it)">{{ extractingPickcode === it.pickcode ? '解压中...' : '云端解压' }}</button>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </template>
      </main>
    </div>

    <!-- Mobile PWA Bottom Navigation -->
    <nav class="md:hidden fixed bottom-0 inset-x-0 z-30 bg-white/95 dark:bg-slate-900/95 backdrop-blur border-t border-slate-200 dark:border-slate-800 grid grid-cols-4 pb-[env(safe-area-inset-bottom)]">
      <button v-for="m in [
        { id: 'tasks', label: '任务' },
        { id: 'workbench', label: '整理' },
        { id: 'plugins', label: '插件' },
        { id: 'logs', label: '日志' }
      ]" :key="m.id"
        class="py-2.5 text-xs font-semibold flex flex-col items-center justify-center"
        :class="tab === m.id ? 'text-accent' : 'text-slate-500'"
        @click="tab = m.id; closePlugin()">
        {{ m.label }}
      </button>
    </nav>

    <FolderPickerModal :open="pickerOpen" :initial-cid="p115Form.cloud_root_cid || '0'" @close="pickerOpen = false" @select="onPicked" />

    <div v-if="toastMsg" class="fixed bottom-20 md:bottom-6 right-5 z-50 px-4 py-2.5 rounded-xl bg-slate-900 text-white text-sm font-medium shadow-xl">
      {{ toastMsg }}
    </div>
  </div>
</template>

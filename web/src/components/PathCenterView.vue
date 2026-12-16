<script setup>
import { ref, onMounted } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import ToggleSwitch from './ToggleSwitch.vue'

const props = defineProps({
  initDirsBusy: { type: Boolean, default: false }
})
const emit = defineEmits(['open-picker', 'init-dirs', 'saved', 'toast'])

const loading = ref(false)
const saving = ref(false)
const statusLoading = ref(false)
const showComposeHint = ref(false)
const initLocalBusy = ref(false)
const activeTab = ref('cloud') // cloud | local | sources

const form = ref({
  p115: { connected: false, cloud_root_cid: '', cloud_root_name: '', offline_cid: '', offline_name: '', offline_date_dir: true },
  unpack: { extract_output_cid: '', extract_output_name: '', original_archive_cid: '' },
  local: { media_root: '/media', work_dir: '/work', extract_output: '', min_free_space_gb: 5 },
  sources: []
})

const localStatus = ref({
  mounts: [],
  sevenzip_available: false,
  sevenzip_bin: '',
  min_free_space_gb: 5
})

const newSrc = ref({ kind: 'cloud_115', name: '', target: '', enabled: true })

async function loadPaths() {
  loading.value = true
  try {
    const res = await api('/api/v1/settings/paths')
    form.value = {
      p115: {
        connected: false,
        cloud_root_cid: '',
        cloud_root_name: '',
        offline_cid: '',
        offline_name: '',
        ...(res.p115 || {}),
        offline_date_dir: res.p115?.offline_date_dir !== false
      },
      unpack: { extract_output_cid: '', extract_output_name: '', original_archive_cid: '', ...(res.unpack || {}) },
      local: { media_root: '/media', work_dir: '/work', extract_output: '', min_free_space_gb: 5, ...(res.local || {}) },
      sources: Array.isArray(res.sources) ? res.sources : []
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    loading.value = false
  }
}

function initCloudDirs() {
  // Send the currently picked root (even before saving) so "一键初始化目录"
  // applies the new root instead of the last saved one.
  emit('init-dirs', {
    root_cid: form.value.p115.cloud_root_cid || '0',
    root_name: form.value.p115.cloud_root_name || ''
  })
}

async function initLocalDirs() {
  if (initLocalBusy.value) return
  initLocalBusy.value = true
  try {
    const res = await api('/api/v1/local/init-dirs', { method: 'POST', body: {} })
    await Promise.all([loadPaths(), loadLocalStatus()])
    emit('toast', `已初始化本地目录：待解压 / 解压输出 / 原包留存（暂存：${res.dirs?.work_dir || '.loom-work'}）`)
  } catch (e) { emit('toast', e.message) }
  finally { initLocalBusy.value = false }
}

async function loadLocalStatus() {
  statusLoading.value = true
  try {
    const res = await api('/api/v1/local/status')
    localStatus.value = {
      mounts: res.mounts || [],
      sevenzip_available: !!res.sevenzip_available,
      sevenzip_bin: res.sevenzip_bin || '',
      min_free_space_gb: res.min_free_space_gb || 5
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    statusLoading.value = false
  }
}

async function refresh() {
  await Promise.all([loadPaths(), loadLocalStatus()])
}

onMounted(refresh)

function pick115(cb) {
  emit('open-picker', cb)
}

function openLocalBrowser(initialPath, cb) {
  emit('open-picker', {
    mode: 'local',
    allowSwitch: false,
    initialPath: initialPath || '',
    onSelect: (f) => {
      if (f && f.path) cb(f.path)
    }
  })
}

function addSourceItem() {
  const target = newSrc.value.target.trim()
  if (!target) {
    emit('toast', newSrc.value.kind === 'local_dir' ? '请填写或选择 NAS 本地路径' : '请填写或选择 115 目录 CID')
    return
  }
  form.value.sources.push({
    id: `src_${Date.now()}`,
    kind: newSrc.value.kind,
    name: newSrc.value.name.trim() || target,
    target,
    enabled: true
  })
  newSrc.value = { kind: newSrc.value.kind, name: '', target: '', enabled: true }
}

function removeSourceItem(idx) {
  form.value.sources.splice(idx, 1)
}

async function save() {
  saving.value = true
  try {
    const minFree = Number(form.value.local.min_free_space_gb)
    form.value.local.min_free_space_gb = Number.isFinite(minFree) && minFree >= 1 ? Math.min(1024, Math.floor(minFree)) : 5
    const res = await api('/api/v1/settings/paths', { method: 'PUT', body: form.value })
    if (res.paths) {
      form.value = {
        ...form.value,
        ...res.paths,
        sources: Array.isArray(res.paths.sources) ? res.paths.sources : []
      }
    }
    await loadLocalStatus()
    emit('saved', res.paths)
    emit('toast', '目录与路径中心配置已保存')
  } catch (e) {
    emit('toast', e.message)
  } finally {
    saving.value = false
  }
}

function mountBadgeClass(m) {
  if (!m.exists || !m.is_dir) return 'bg-slate-500/10 text-ink-muted ring-slate-500/20'
  if (!m.readable || !m.writable || m.low_space) return 'bg-amber-500/10 text-amber-600 dark:text-amber-300 ring-amber-500/25'
  return 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 ring-emerald-500/25'
}

function mountBadgeText(m) {
  if (!m.exists || !m.is_dir) return '未挂载'
  if (!m.readable) return '不可读'
  if (!m.writable) return '只读'
  if (m.low_space) return '空间不足'
  return '正常可读写'
}

defineExpose({ save, saving, refresh })
</script>

<template>
  <div class="space-y-4">
    <!-- Tab Switcher -->
    <div class="flex items-center justify-between gap-3 flex-wrap">
      <div class="inline-flex p-1 rounded-xl bg-subtle/70 border border-subtle gap-1">
        <button
          type="button"
          class="h-8 px-3.5 rounded-lg text-xs font-semibold transition"
          :class="activeTab === 'cloud' ? 'bg-surface text-ink shadow-sm' : 'text-ink-secondary hover:text-ink'"
          @click="activeTab = 'cloud'"
        >
          115 云端目录
        </button>
        <button
          type="button"
          class="h-8 px-3.5 rounded-lg text-xs font-semibold transition inline-flex items-center gap-1.5"
          :class="activeTab === 'local' ? 'bg-surface text-ink shadow-sm' : 'text-ink-secondary hover:text-ink'"
          @click="activeTab = 'local'"
        >
          <span>NAS 本地目录</span>
          <span
            class="w-1.5 h-1.5 rounded-full"
            :class="localStatus.sevenzip_available ? 'bg-emerald-500' : 'bg-amber-500'"
            :title="localStatus.sevenzip_available ? '7-Zip 就绪' : '7-Zip 未检测到'"
          />
        </button>
        <button
          type="button"
          class="h-8 px-3.5 rounded-lg text-xs font-semibold transition inline-flex items-center gap-1.5"
          :class="activeTab === 'sources' ? 'bg-surface text-ink shadow-sm' : 'text-ink-secondary hover:text-ink'"
          @click="activeTab = 'sources'"
        >
          <span>监控与快捷目录</span>
          <span v-if="form.sources.length" class="px-1.5 py-0.2 rounded-full text-[11px] bg-accent/15 text-accent font-mono">{{ form.sources.length }}</span>
        </button>
      </div>
    </div>

    <!-- Tab 1: 115 Cloud Default Directories -->
    <section v-if="activeTab === 'cloud'" class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
      <div class="px-4 py-3 bg-subtle/30 flex items-center justify-between gap-2">
        <h3 class="text-sm font-bold text-ink">115 云端默认目录</h3>
        <button :disabled="initDirsBusy" class="shrink-0 h-8 px-3 rounded-lg bg-accent/10 text-accent ring-1 ring-inset ring-accent/25 hover:bg-accent hover:text-accent-fg text-xs font-semibold transition disabled:opacity-50" @click="initCloudDirs">
          {{ initDirsBusy ? '创建中...' : '一键初始化目录' }}
        </button>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div class="min-w-0 flex-1">
          <div class="text-sm font-semibold text-ink">云根目录</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto shrink-0">
          <button type="button" :title="form.p115.cloud_root_cid ? `CID: ${form.p115.cloud_root_cid}` : ''" class="flex-1 sm:w-60 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition" @click="pick115(f => { form.p115.cloud_root_cid = f.cid; form.p115.cloud_root_name = f.name })">
            <span class="truncate" :class="form.p115.cloud_root_cid ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(form.p115.cloud_root_cid, form.p115.cloud_root_name, '115 根目录（默认）') }}</span>
            <span v-if="form.p115.cloud_root_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="form.p115.cloud_root_cid = ''; form.p115.cloud_root_name = ''">×</span>
          </button>
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="pick115(f => { form.p115.cloud_root_cid = f.cid; form.p115.cloud_root_name = f.name })">选目录</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div class="min-w-0 flex-1">
          <div class="text-sm font-semibold text-ink">离线下载目录</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto shrink-0">
          <button type="button" :title="form.p115.offline_cid ? `CID: ${form.p115.offline_cid}` : ''" class="flex-1 sm:w-60 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition" @click="pick115(f => { form.p115.offline_cid = f.cid; form.p115.offline_name = f.name })">
            <span class="truncate" :class="form.p115.offline_cid ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(form.p115.offline_cid, form.p115.offline_name, '选择离线下载目录') }}</span>
            <span v-if="form.p115.offline_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="form.p115.offline_cid = ''; form.p115.offline_name = ''">×</span>
          </button>
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="pick115(f => { form.p115.offline_cid = f.cid; form.p115.offline_name = f.name })">选目录</button>
        </div>
      </div>

      <div class="px-4 py-3.5 flex items-center justify-between gap-4">
        <div class="min-w-0 flex-1">
          <div class="text-sm font-semibold text-ink">离线按当天日期建子目录</div>
          <div class="text-xs text-ink-muted mt-0.5">离线路径：离线下载/YYYY-MM-DD/（开启后每次离线自动归入当天日期夹）</div>
        </div>
        <ToggleSwitch v-model="form.p115.offline_date_dir" class="shrink-0" aria-label="离线按当天日期建子目录" />
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div class="min-w-0 flex-1">
          <div class="text-sm font-semibold text-ink">解压输出目录</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto shrink-0">
          <button type="button" :title="form.unpack.extract_output_cid ? `CID: ${form.unpack.extract_output_cid}` : ''" class="flex-1 sm:w-60 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition" @click="pick115(f => { form.unpack.extract_output_cid = f.cid; form.unpack.extract_output_name = f.name })">
            <span class="truncate" :class="form.unpack.extract_output_cid ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(form.unpack.extract_output_cid, form.unpack.extract_output_name, '留空则解压至源目录') }}</span>
            <span v-if="form.unpack.extract_output_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="form.unpack.extract_output_cid = ''; form.unpack.extract_output_name = ''">×</span>
          </button>
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="pick115(f => { form.unpack.extract_output_cid = f.cid; form.unpack.extract_output_name = f.name })">选目录</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div class="min-w-0 flex-1">
          <div class="text-sm font-semibold text-ink">原包留存目录</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto shrink-0">
          <button type="button" :title="form.unpack.original_archive_cid ? `CID: ${form.unpack.original_archive_cid}` : ''" class="flex-1 sm:w-60 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition" @click="pick115(f => { form.unpack.original_archive_cid = f.cid })">
            <span class="truncate" :class="form.unpack.original_archive_cid ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(form.unpack.original_archive_cid, '', '选择原包留存目录') }}</span>
            <span v-if="form.unpack.original_archive_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="form.unpack.original_archive_cid = ''">×</span>
          </button>
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="pick115(f => { form.unpack.original_archive_cid = f.cid })">选目录</button>
        </div>
      </div>
    </section>

    <!-- Tab 2: NAS Local Paths + Mount Health -->
    <div v-else-if="activeTab === 'local'" class="space-y-4">
      <section class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
        <div class="px-4 py-3 bg-subtle/30 flex items-center justify-between gap-2">
          <h3 class="text-sm font-bold text-ink">NAS 本地挂载路径</h3>
          <button :disabled="initLocalBusy" class="shrink-0 h-8 px-3 rounded-lg bg-accent/10 text-accent ring-1 ring-inset ring-accent/25 hover:bg-accent hover:text-accent-fg text-xs font-semibold transition disabled:opacity-50" @click="initLocalDirs">
            {{ initLocalBusy ? '创建中...' : '一键初始化目录' }}
          </button>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-semibold text-ink">媒体总目录</div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto shrink-0">
            <input v-model="form.local.media_root" placeholder="/media" class="flex-1 sm:w-56 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
            <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="openLocalBrowser(form.local.media_root, p => form.local.media_root = p)">浏览</button>
          </div>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-semibold text-ink">7-Zip 暂存盘</div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto shrink-0">
            <input v-model="form.local.work_dir" placeholder="/work" class="flex-1 sm:w-56 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
            <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="openLocalBrowser(form.local.work_dir, p => form.local.work_dir = p)">浏览</button>
          </div>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-semibold text-ink">本地解压输出目录</div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto shrink-0">
            <input v-model="form.local.extract_output" placeholder="/media/解压输出" class="flex-1 sm:w-56 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
            <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="openLocalBrowser(form.local.extract_output || form.local.media_root, p => form.local.extract_output = p)">浏览</button>
          </div>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-semibold text-ink">最小剩余空间保护（GB）</div>
          </div>
          <input v-model.number="form.local.min_free_space_gb" type="number" min="1" max="1024" class="w-28 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
        </div>
      </section>

      <section class="loom-card rounded-2xl overflow-hidden">
        <div class="px-4 py-3 border-b border-subtle flex items-center justify-between gap-2 bg-subtle/30">
          <div class="flex items-center gap-2">
            <h3 class="text-sm font-bold text-ink">挂载体检</h3>
            <span class="inline-flex items-center px-2 py-0.5 rounded-full text-xs font-medium ring-1 ring-inset"
                  :class="localStatus.sevenzip_available ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 ring-emerald-500/20' : 'bg-amber-500/10 text-amber-600 dark:text-amber-300 ring-amber-500/20'">
              7-Zip {{ localStatus.sevenzip_available ? '就绪' : '未检测到' }}
            </span>
          </div>
          <div class="flex items-center gap-2 shrink-0">
            <button class="text-xs text-accent font-semibold hover:underline" @click="showComposeHint = !showComposeHint">
              {{ showComposeHint ? '收起示例' : '挂载示例' }}
            </button>
            <button :disabled="statusLoading" class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold transition disabled:opacity-50" @click="loadLocalStatus">
              {{ statusLoading ? '检测中...' : '刷新' }}
            </button>
          </div>
        </div>
        <div class="p-3.5 space-y-2.5">
          <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
            <div v-for="m in localStatus.mounts" :key="m.key" class="rounded-xl border border-subtle bg-subtle/35 p-2.5 space-y-1">
              <div class="flex items-center justify-between gap-2">
                <span class="text-xs font-semibold text-ink truncate">{{ m.label }}</span>
                <span class="shrink-0 inline-flex items-center px-2 py-0.5 rounded-full text-xs font-semibold ring-1 ring-inset" :class="mountBadgeClass(m)">
                  {{ mountBadgeText(m) }}
                </span>
              </div>
              <div class="text-xs font-mono text-ink-secondary truncate" :title="m.path">{{ m.path }}</div>
              <div v-if="m.exists && m.total_bytes > 0" class="text-xs text-ink-muted num-tabular">
                剩余 <span class="font-semibold text-ink">{{ m.free_gb }} GB</span> / {{ m.total_gb }} GB
              </div>
              <div v-if="m.warning" class="text-xs text-amber-600 dark:text-amber-400">{{ m.warning }}</div>
            </div>
          </div>
          <pre v-if="showComposeHint" class="p-3 rounded-xl bg-subtle/70 border border-subtle text-xs font-mono text-ink-secondary overflow-x-auto leading-relaxed">volumes:
  - /volume1/docker/loom/data:/data
  - /volume1/Loom:/media</pre>
        </div>
      </section>
    </div>

    <!-- Tab 3: Monitored & Quick-Scan Sources -->
    <section v-else class="loom-card rounded-2xl overflow-hidden">
      <div class="px-4 py-3 bg-subtle/30 border-b border-subtle flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h3 class="text-sm font-bold text-ink">监控与快捷目录</h3>
          <p class="text-xs text-ink-muted mt-0.5">NAS 本地每 5 分钟自动解压；115 云端作为解压中心快捷入口</p>
        </div>
        <div class="inline-flex p-0.5 rounded-lg bg-surface border border-subtle gap-0.5">
          <button
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-semibold transition"
            :class="newSrc.kind === 'cloud_115' ? 'bg-accent text-accent-fg' : 'text-ink-secondary hover:text-ink'"
            @click="newSrc.kind = 'cloud_115'; newSrc.target = ''"
          >
            115 云端
          </button>
          <button
            type="button"
            class="h-7 px-2.5 rounded-md text-xs font-semibold transition"
            :class="newSrc.kind === 'local_dir' ? 'bg-accent text-accent-fg' : 'text-ink-secondary hover:text-ink'"
            @click="newSrc.kind = 'local_dir'; newSrc.target = ''"
          >
            NAS 本地
          </button>
        </div>
      </div>

      <div class="p-4 space-y-3.5">
        <!-- Clean Add Row -->
        <div class="flex flex-col sm:flex-row gap-2">
          <div class="flex gap-1.5 flex-1 min-w-0">
            <button
              v-if="newSrc.kind === 'cloud_115'"
              type="button"
              :title="newSrc.target ? `CID: ${newSrc.target}` : ''"
              class="flex-1 min-w-0 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong truncate transition"
              :class="newSrc.target ? 'text-ink font-medium' : 'text-ink-muted'"
              @click="pick115(f => { newSrc.target = f.cid; if (!newSrc.name) newSrc.name = f.name })"
            >
              {{ displayCIDName(newSrc.target, '', '点击选择 115 目录') }}
            </button>
            <input
              v-else
              v-model="newSrc.target"
              placeholder="/media/待解压"
              class="flex-1 min-w-0 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
            />
            <button
              v-if="newSrc.kind === 'cloud_115'"
              type="button"
              class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold"
              @click="pick115(f => { newSrc.target = f.cid; if (!newSrc.name) newSrc.name = f.name })"
            >
              选目录
            </button>
            <button
              v-else
              type="button"
              class="shrink-0 h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold"
              @click="openLocalBrowser(form.local.media_root, p => { newSrc.target = p; if (!newSrc.name) newSrc.name = p.split('/').filter(Boolean).pop() || p })"
            >
              浏览
            </button>
          </div>
          <input
            v-model="newSrc.name"
            placeholder="名称（选填）"
            class="sm:w-44 h-10 px-3.5 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent"
          />
          <button
            type="button"
            class="shrink-0 h-10 px-4 rounded-xl bg-accent/10 text-accent ring-1 ring-inset ring-accent/25 hover:bg-accent hover:text-accent-fg text-xs font-semibold transition"
            @click="addSourceItem"
          >
            + 添加
          </button>
        </div>

        <div v-if="!form.sources.length" class="py-8 text-center text-xs text-ink-muted rounded-xl border border-dashed border-subtle">
          暂无目录，选择上方目录后点击「+ 添加」
        </div>
        <div v-else class="divide-y divide-[var(--border-subtle)] rounded-xl border border-subtle overflow-hidden">
          <div v-for="(s, idx) in form.sources" :key="s.id || idx" class="px-3.5 py-2.5 flex items-center justify-between gap-3 bg-surface">
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2">
                <span class="px-1.5 py-0.5 rounded text-xs font-semibold shrink-0" :class="s.kind === 'local_dir' ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400' : 'bg-blue-500/10 text-blue-600 dark:text-blue-400'">
                  {{ s.kind === 'local_dir' ? 'NAS' : '115' }}
                </span>
                <span class="text-sm font-medium text-ink truncate">{{ s.name }}</span>
              </div>
              <div class="text-xs font-mono text-ink-muted truncate mt-0.5" :title="s.target">{{ s.kind === 'cloud_115' ? displayCIDName(s.target, '', s.target) : s.target }}</div>
            </div>
            <div class="flex items-center gap-2.5 shrink-0">
              <ToggleSwitch v-model="s.enabled" />
              <button type="button" class="px-2 py-1 text-xs rounded-lg text-rose-500 hover:bg-rose-500/10 transition" @click="removeSourceItem(idx)">删除</button>
            </div>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

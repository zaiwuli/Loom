<script setup>
import { ref, onMounted } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import ToggleSwitch from './ToggleSwitch.vue'

const props = defineProps({
  initDirsBusy: { type: Boolean, default: false },
  outputIdxStats: { type: Object, default: () => ({ indexed_count: 0, updated_at: 0 }) },
  outputIdxSyncing: { type: Boolean, default: false }
})
const emit = defineEmits(['open-picker', 'init-dirs', 'sync-index', 'saved', 'toast'])

const loading = ref(false)
const saving = ref(false)
const statusLoading = ref(false)
const showComposeHint = ref(false)
const initLocalBusy = ref(false)

const form = ref({
  p115: { connected: false, cloud_root_cid: '', cloud_root_name: '', offline_cid: '', offline_name: '' },
  unpack: { extract_output_cid: '', extract_output_name: '', original_archive_cid: '' },
  archive: { default_output_root_cid: '', default_output_root_name: '' },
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
      p115: { connected: false, cloud_root_cid: '', cloud_root_name: '', offline_cid: '', offline_name: '', ...(res.p115 || {}) },
      unpack: { extract_output_cid: '', extract_output_name: '', original_archive_cid: '', ...(res.unpack || {}) },
      archive: { default_output_root_cid: '', ...(res.archive || {}) },
      local: { media_root: '/media', work_dir: '/work', extract_output: '', min_free_space_gb: 5, ...(res.local || {}) },
      sources: Array.isArray(res.sources) ? res.sources : []
    }
  } catch (e) {
    emit('toast', e.message)
  } finally {
    loading.value = false
  }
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
    <!-- 1. Container Mount Health Check -->
    <section class="loom-card rounded-2xl overflow-hidden">
      <div class="px-4 py-3 border-b border-subtle flex items-center justify-between gap-2 bg-subtle/30">
        <div>
          <h3 class="text-base font-bold text-ink">NAS 容器挂载体检</h3>
          <p class="text-xs text-ink-muted mt-0.5">实时检测本地媒体总目录、7-Zip 暂存盘读写权限与剩余空间（防爆盘）</p>
        </div>
        <div class="flex items-center gap-2 shrink-0">
          <span class="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium ring-1 ring-inset"
                :class="localStatus.sevenzip_available ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 ring-emerald-500/20' : 'bg-amber-500/10 text-amber-600 dark:text-amber-300 ring-amber-500/20'">
            7-Zip {{ localStatus.sevenzip_available ? '就绪' : '未检测到' }}
          </span>
          <button :disabled="statusLoading" class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold transition disabled:opacity-50" @click="loadLocalStatus">
            {{ statusLoading ? '检测中...' : '重新体检' }}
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
              剩余 <span class="font-semibold text-ink">{{ m.free_gb }} GB</span> / 总计 {{ m.total_gb }} GB
            </div>
            <div v-if="m.warning" class="text-xs text-amber-600 dark:text-amber-400">{{ m.warning }}</div>
          </div>
        </div>

        <div class="flex items-center justify-between text-xs pt-1">
          <span class="text-ink-muted">遵循「挂大不挂小」规范：在 Docker Compose 一次性挂载父级媒体总目录与独立暂存盘。</span>
          <button class="shrink-0 text-accent font-semibold hover:underline ml-2" @click="showComposeHint = !showComposeHint">
            {{ showComposeHint ? '收起示例' : '查看挂载示例' }}
          </button>
        </div>
        <pre v-if="showComposeHint" class="p-3 rounded-xl bg-subtle/70 border border-subtle text-xs font-mono text-ink-secondary overflow-x-auto leading-relaxed">volumes:
  - /volume1/docker/loom/data:/data
  # 单挂一个本地总目录，Loom 自动在里面建 待解压 / 解压输出 / 原包留存 / .loom-work：
  - /volume1/Loom:/media
  # 如需同时挂载 CloudDrive2（115），保留 :rslave：
  # - /volume1/CloudNAS:/media/115:rslave</pre>
      </div>
    </section>

    <!-- 2 & 3. 115 Cloud + NAS Local Paths Side-by-Side on Desktop -->
    <div class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
    <!-- 2. 115 Cloud Default Directories -->
    <section class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
      <div class="px-4 py-3 bg-subtle/30 flex items-center justify-between gap-2">
        <div>
          <h3 class="text-base font-bold text-ink">115 云端默认目录</h3>
          <p class="text-xs text-ink-muted mt-0.5">一页配齐云根目录、离线下载、解压输出与归档分类库，自动同步至各业务插件</p>
        </div>
        <button :disabled="initDirsBusy" class="shrink-0 h-8 px-3 rounded-lg bg-accent/10 text-accent ring-1 ring-inset ring-accent/25 hover:bg-accent hover:text-accent-fg text-xs font-semibold transition disabled:opacity-50" @click="emit('init-dirs')">
          {{ initDirsBusy ? '创建中...' : '一键初始化标准目录' }}
        </button>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">云根目录 CID</div>
          <div class="text-xs text-ink-muted mt-0.5">作为 115 扫描与一键初始化标准目录的根锚点</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto">
          <button type="button" :title="form.p115.cloud_root_cid ? `CID: ${form.p115.cloud_root_cid}` : ''" class="flex-1 sm:w-56 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition" @click="pick115(f => { form.p115.cloud_root_cid = f.cid; form.p115.cloud_root_name = f.name })">
            <span class="truncate" :class="form.p115.cloud_root_cid ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(form.p115.cloud_root_cid, form.p115.cloud_root_name, '115 根目录（默认）') }}</span>
            <span v-if="form.p115.cloud_root_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="form.p115.cloud_root_cid = ''; form.p115.cloud_root_name = ''">×</span>
          </button>
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="pick115(f => { form.p115.cloud_root_cid = f.cid; form.p115.cloud_root_name = f.name })">选目录</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">默认离线下载目录 CID</div>
          <div class="text-xs text-ink-muted mt-0.5">离线导入页面与外部 API 提交磁力/电驴任务的默认落盘目录</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto">
          <button type="button" :title="form.p115.offline_cid ? `CID: ${form.p115.offline_cid}` : ''" class="flex-1 sm:w-56 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition" @click="pick115(f => { form.p115.offline_cid = f.cid; form.p115.offline_name = f.name })">
            <span class="truncate" :class="form.p115.offline_cid ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(form.p115.offline_cid, form.p115.offline_name, '推荐指向「离线下载」') }}</span>
            <span v-if="form.p115.offline_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="form.p115.offline_cid = ''; form.p115.offline_name = ''">×</span>
          </button>
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="pick115(f => { form.p115.offline_cid = f.cid; form.p115.offline_name = f.name })">选目录</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">默认解压输出目录 CID</div>
          <div class="text-xs text-ink-muted mt-0.5">115 云解压与自动接力解压产物的默认落盘目录</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto">
          <button type="button" :title="form.unpack.extract_output_cid ? `CID: ${form.unpack.extract_output_cid}` : ''" class="flex-1 sm:w-56 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition" @click="pick115(f => { form.unpack.extract_output_cid = f.cid; form.unpack.extract_output_name = f.name })">
            <span class="truncate" :class="form.unpack.extract_output_cid ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(form.unpack.extract_output_cid, form.unpack.extract_output_name, '留空则解压至源目录') }}</span>
            <span v-if="form.unpack.extract_output_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="form.unpack.extract_output_cid = ''; form.unpack.extract_output_name = ''">×</span>
          </button>
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="pick115(f => { form.unpack.extract_output_cid = f.cid; form.unpack.extract_output_name = f.name })">选目录</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">默认归档分类库根目录 CID</div>
          <div class="text-xs text-ink-muted mt-0.5">整理工作台将清洗分类后的媒体统一归档到此媒体库根目录</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto">
          <button type="button" :title="form.archive.default_output_root_cid ? `CID: ${form.archive.default_output_root_cid}` : ''" class="flex-1 sm:w-56 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition" @click="pick115(f => { form.archive.default_output_root_cid = f.cid; form.archive.default_output_root_name = f.name })">
            <span class="truncate" :class="form.archive.default_output_root_cid ? 'text-ink font-medium' : 'text-ink-muted'">{{ displayCIDName(form.archive.default_output_root_cid, form.archive.default_output_root_name, '选择最终归档分类库') }}</span>
            <span v-if="form.archive.default_output_root_cid" class="text-xs text-ink-muted hover:text-rose-500 px-1" @click.stop="form.archive.default_output_root_cid = ''; form.archive.default_output_root_name = ''">×</span>
          </button>
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold shrink-0" @click="pick115(f => { form.archive.default_output_root_cid = f.cid; form.archive.default_output_root_name = f.name })">选目录</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">归档分类库 SHA1 指纹索引（跨库查重）</div>
          <div class="text-xs text-ink-muted mt-0.5">当前已收录 <span class="font-mono text-ink">{{ outputIdxStats.indexed_count || 0 }}</span> 条文件指纹，后续归档自动增量更新（0 额外请求）</div>
        </div>
        <button :disabled="outputIdxSyncing" class="shrink-0 h-9 px-3.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-semibold transition disabled:opacity-50" @click="emit('sync-index')">
          {{ outputIdxSyncing ? '同步中...' : '同步指纹索引' }}
        </button>
      </div>
    </section>

    <!-- 3. NAS Local Mount & Staging Paths -->
    <section class="loom-card rounded-2xl divide-y divide-[var(--border-subtle)] overflow-hidden">
      <div class="px-4 py-3 bg-subtle/30 flex items-center justify-between gap-2">
        <div>
          <h3 class="text-base font-bold text-ink">NAS 本地挂载与暂存路径</h3>
          <p class="text-xs text-ink-muted mt-0.5">单挂 /media 总目录即可一键生成「待解压 / 解压输出 / 原包留存 / .loom-work」</p>
        </div>
        <button :disabled="initLocalBusy" class="shrink-0 h-8 px-3 rounded-lg bg-accent/10 text-accent ring-1 ring-inset ring-accent/25 hover:bg-accent hover:text-accent-fg text-xs font-semibold transition disabled:opacity-50" @click="initLocalDirs">
          {{ initLocalBusy ? '创建中...' : '一键初始化本地目录' }}
        </button>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">NAS 媒体总目录</div>
          <div class="text-xs text-ink-muted mt-0.5">容器内父级总目录（默认 /media），本地浏览与监控均限制在此范围内</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto">
          <input v-model="form.local.media_root" placeholder="/media" class="flex-1 sm:w-52 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold" @click="openLocalBrowser(form.local.media_root, p => form.local.media_root = p)">浏览</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">本地 7-Zip 暂存盘</div>
          <div class="text-xs text-ink-muted mt-0.5">流式拉取与本地解压的临时工作区（默认 /work），解压完成后自动清理</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto">
          <input v-model="form.local.work_dir" placeholder="/work" class="flex-1 sm:w-52 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold" @click="openLocalBrowser(form.local.work_dir, p => form.local.work_dir = p)">浏览</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">本地解压输出目录（选填）</div>
          <div class="text-xs text-ink-muted mt-0.5">留空时优先落盘到 /media/解压输出，未挂载则回退至 /data/extracted</div>
        </div>
        <div class="flex gap-2 w-full sm:w-auto">
          <input v-model="form.local.extract_output" placeholder="如 /media/解压输出" class="flex-1 sm:w-52 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
          <button class="h-10 px-3.5 rounded-xl border border-subtle bg-surface hover:border-strong text-sm font-semibold" @click="openLocalBrowser(form.local.extract_output || form.local.media_root, p => form.local.extract_output = p)">浏览</button>
        </div>
      </div>

      <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div>
          <div class="text-[15px] font-semibold text-ink">暂存盘最小剩余空间阈值（GB）</div>
          <div class="text-xs text-ink-muted mt-0.5">本地 7-Zip 解压前自动检查剩余空间，低于此值将拒绝执行防爆盘</div>
        </div>
        <input v-model.number="form.local.min_free_space_gb" type="number" min="1" max="1024" class="w-28 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
      </div>
    </section>

    </div>

    <!-- 4. Unified Monitored Sources (115 + Local) -->
    <section class="loom-card rounded-2xl overflow-hidden">
      <div class="px-4 py-3 bg-subtle/30 border-b border-subtle">
        <h3 class="text-base font-bold text-ink">自动监控与快捷扫描目录（NAS 本地 + 115 云端）</h3>
        <p class="text-xs text-ink-muted mt-0.5">NAS 本地目录每 90 秒后台自动监听解压；115 云端目录防风控不做高频轮询，将作为解压中心快捷入口（云端自动触发请配 Bark 联动或定时计划）</p>
      </div>
      <div class="p-4 space-y-3">
        <div class="grid grid-cols-1 sm:grid-cols-12 gap-2">
          <select v-model="newSrc.kind" @change="newSrc.target = ''" class="sm:col-span-3 h-10 px-3 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent">
            <option value="cloud_115">115 云端目录</option>
            <option value="local_dir">NAS 本地挂载目录</option>
          </select>
          <input v-model="newSrc.name" placeholder="来源名称（如 离线收件箱）" class="sm:col-span-3 h-10 px-3 rounded-xl text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
          <div class="sm:col-span-4 flex gap-1.5">
            <button v-if="newSrc.kind === 'cloud_115'" type="button" :title="newSrc.target ? `CID: ${newSrc.target}` : ''" class="flex-1 min-w-0 h-10 px-3.5 rounded-xl text-sm text-left bg-subtle/60 border border-subtle hover:border-strong truncate transition" :class="newSrc.target ? 'text-ink font-medium' : 'text-ink-muted'" @click="pick115(f => { newSrc.target = f.cid; if (!newSrc.name) newSrc.name = f.name })">{{ displayCIDName(newSrc.target, '', '点击选择 115 目录') }}</button>
            <input v-else v-model="newSrc.target" placeholder="/loom/downloads" class="flex-1 min-w-0 h-10 px-3.5 rounded-xl font-mono text-sm bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
            <button v-if="newSrc.kind === 'cloud_115'" class="shrink-0 h-10 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="pick115(f => { newSrc.target = f.cid; if (!newSrc.name) newSrc.name = f.name })">选目录</button>
            <button v-else class="shrink-0 h-10 px-3 rounded-xl border border-subtle bg-surface hover:border-strong text-xs font-semibold" @click="openLocalBrowser(form.local.media_root, p => { newSrc.target = p; if (!newSrc.name) newSrc.name = p.split('/').filter(Boolean).pop() || p })">浏览</button>
          </div>
          <button class="sm:col-span-2 h-10 px-3 rounded-xl bg-accent/10 text-accent ring-1 ring-inset ring-accent/25 hover:bg-accent hover:text-accent-fg text-xs font-semibold transition" @click="addSourceItem">+ 添加</button>
        </div>

        <div v-if="!form.sources.length" class="py-6 text-center text-xs text-ink-muted rounded-xl border border-dashed border-subtle">
          暂无自动监控目录，可在上方添加 115 云端或 NAS 本地目录。
        </div>
        <div v-else class="divide-y divide-[var(--border-subtle)] rounded-xl border border-subtle overflow-hidden">
          <div v-for="(s, idx) in form.sources" :key="s.id || idx" class="px-3.5 py-2.5 flex items-center justify-between gap-3 bg-surface">
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2">
                <span class="px-1.5 py-0.5 rounded text-xs font-semibold" :class="s.kind === 'local_dir' ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400' : 'bg-blue-500/10 text-blue-600 dark:text-blue-400'">
                  {{ s.kind === 'local_dir' ? 'NAS 本地' : '115 云端' }}
                </span>
                <span class="text-xs font-semibold text-ink truncate">{{ s.name }}</span>
              </div>
              <div class="text-xs text-ink-muted truncate mt-0.5" :title="s.target">{{ s.kind === 'cloud_115' ? displayCIDName(s.target, "", s.target) : s.target }}</div>
            </div>
            <div class="flex items-center gap-2.5 shrink-0">
              <ToggleSwitch v-model="s.enabled" />
              <button class="px-2 py-1 text-xs rounded-lg text-rose-500 hover:bg-rose-500/10 transition" @click="removeSourceItem(idx)">删除</button>
            </div>
          </div>
        </div>
      </div>
    </section>

  </div>
</template>

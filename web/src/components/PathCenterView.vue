<script setup>
import { ref, onMounted } from 'vue'
import { api } from '../api/client'
import { displayCIDName } from '../api/cidNames'
import PluginIcon from './PluginIcon.vue'
import ToggleSwitch from './ToggleSwitch.vue'

defineProps({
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
    emit('toast', `已初始化本地目录: 待解压 / 解压输出 / 原包留存（暂存: ${res.dirs?.work_dir || '.loom-work'}）`)
  } catch (e) {
    emit('toast', e.message)
  } finally {
    initLocalBusy.value = false
  }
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
  if (!m.exists || !m.is_dir) return 'bg-subtle text-ink-muted'
  if (!m.readable || !m.writable || m.low_space) return 'bg-amber-500/10 text-amber-700 dark:text-amber-300'
  return 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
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
    <!-- 1. NAS Mount Health Check -->
    <section class="loom-panel rounded-xl overflow-hidden">
      <div class="px-4 py-3 border-b border-subtle flex items-center justify-between gap-2 bg-subtle/40">
        <div>
          <h3 class="text-sm font-semibold text-ink">NAS 容器挂载体检</h3>
          <p class="text-xs text-ink-muted mt-0.5">实时检测本地媒体总目录、7-Zip 暂存盘读写权限与剩余空间</p>
        </div>
        <div class="flex items-center gap-2 shrink-0">
          <span
            class="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs font-medium"
            :class="localStatus.sevenzip_available ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' : 'bg-amber-500/10 text-amber-700 dark:text-amber-300'"
          >
            7-Zip {{ localStatus.sevenzip_available ? '就绪' : '未检测到' }}
          </span>
          <button
            type="button"
            :disabled="statusLoading"
            class="h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium whitespace-nowrap transition-colors disabled:opacity-50"
            @click="loadLocalStatus"
          >
            {{ statusLoading ? '检测中...' : '重新体检' }}
          </button>
        </div>
      </div>

      <div class="p-4 space-y-3">
        <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
          <div v-for="m in localStatus.mounts" :key="m.key" class="rounded-lg border border-subtle bg-subtle/35 p-3 space-y-1">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-semibold text-ink truncate">{{ m.label }}</span>
              <span class="shrink-0 inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium" :class="mountBadgeClass(m)">
                {{ mountBadgeText(m) }}
              </span>
            </div>
            <div class="text-xs font-mono text-ink-secondary truncate" :title="m.path">{{ m.path }}</div>
            <div v-if="m.exists && m.total_bytes > 0" class="text-xs text-ink-muted font-mono num-tabular">
              剩余 <span class="font-semibold text-ink">{{ m.free_gb }} GB</span> / {{ m.total_gb }} GB
            </div>
            <div v-if="m.warning" class="text-xs text-amber-700 dark:text-amber-300">{{ m.warning }}</div>
          </div>
        </div>

        <div class="flex items-center justify-between text-xs pt-0.5 gap-2">
          <span class="text-ink-muted">遵循「挂大不挂小」规范: 在 Docker Compose 一次性挂载父级媒体总目录与独立暂存盘。</span>
          <button type="button" class="shrink-0 text-accent font-medium hover:underline" @click="showComposeHint = !showComposeHint">
            {{ showComposeHint ? '收起示例' : '查看挂载示例' }}
          </button>
        </div>
        <pre v-if="showComposeHint" class="p-3 rounded-lg bg-subtle/70 border border-subtle text-xs font-mono text-ink-secondary overflow-x-auto leading-relaxed">volumes:
  - /volume1/docker/loom/data:/data
  # 单挂一个本地总目录，Loom 自动在里面建 待解压 / 解压输出 / 原包留存 / .loom-work:
  - /volume1/Loom:/media
  # 如需同时挂载 CloudDrive2（115），保留 :rslave:
  # - /volume1/CloudNAS:/media/115:rslave</pre>
      </div>
    </section>

    <!-- 2 & 3. 115 Cloud + NAS Local Paths -->
    <div class="grid grid-cols-1 xl:grid-cols-2 gap-4 items-start">
      <section class="loom-panel rounded-xl divide-y divide-[var(--border-subtle)] overflow-hidden">
        <div class="px-4 py-3 bg-subtle/40 flex items-center justify-between gap-2">
          <div>
            <h3 class="text-sm font-semibold text-ink">115 云端默认目录</h3>
            <p class="text-xs text-ink-muted mt-0.5">统一配置云根目录、离线下载、解压输出与归档分类库</p>
          </div>
          <button
            type="button"
            :disabled="initDirsBusy"
            class="shrink-0 h-8 px-3 rounded-lg bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-50"
            @click="emit('init-dirs')"
          >
            {{ initDirsBusy ? '创建中...' : '一键初始化标准目录' }}
          </button>
        </div>

        <div
          v-for="row in [
            { title: '云根目录 CID', desc: '作为 115 扫描与初始化标准目录的根锚点', cid: form.p115.cloud_root_cid, name: form.p115.cloud_root_name, fb: '115 根目录（默认）', set: (f) => { form.p115.cloud_root_cid = f.cid; form.p115.cloud_root_name = f.name }, clear: () => { form.p115.cloud_root_cid = ''; form.p115.cloud_root_name = '' } },
            { title: '默认离线下载目录 CID', desc: '离线导入与外部 API 提交任务的默认落盘目录', cid: form.p115.offline_cid, name: form.p115.offline_name, fb: '推荐指向「离线下载」', set: (f) => { form.p115.offline_cid = f.cid; form.p115.offline_name = f.name }, clear: () => { form.p115.offline_cid = ''; form.p115.offline_name = '' } },
            { title: '默认解压输出目录 CID', desc: '115 云解压与自动接力解压产物的默认落盘目录', cid: form.unpack.extract_output_cid, name: form.unpack.extract_output_name, fb: '留空则解压至源目录', set: (f) => { form.unpack.extract_output_cid = f.cid; form.unpack.extract_output_name = f.name }, clear: () => { form.unpack.extract_output_cid = ''; form.unpack.extract_output_name = '' } },
            { title: '默认归档分类库根目录 CID', desc: '整理工作台将分类清洗后的媒体归档到此媒体库', cid: form.archive.default_output_root_cid, name: form.archive.default_output_root_name, fb: '选择最终归档分类库', set: (f) => { form.archive.default_output_root_cid = f.cid; form.archive.default_output_root_name = f.name }, clear: () => { form.archive.default_output_root_cid = ''; form.archive.default_output_root_name = '' } }
          ]"
          :key="row.title"
          class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5"
        >
          <div>
            <div class="text-sm font-medium text-ink">{{ row.title }}</div>
            <div class="text-xs text-ink-muted mt-0.5">{{ row.desc }}</div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto">
            <button
              type="button"
              :title="row.cid ? `CID: ${row.cid}` : ''"
              class="flex-1 sm:w-48 h-9 px-3 rounded-lg text-xs text-left bg-subtle/60 border border-subtle hover:border-strong flex items-center justify-between gap-2 min-w-0 transition-colors"
              @click="pick115(row.set)"
            >
              <span class="truncate" :class="row.cid ? 'text-ink font-medium' : 'text-ink-muted'">
                {{ displayCIDName(row.cid, row.name, row.fb) }}
              </span>
              <span v-if="row.cid" role="button" aria-label="清空所选目录" class="text-ink-muted hover:text-red-600" @click.stop="row.clear()">
                <PluginIcon icon="x" class="w-3.5 h-3.5" />
              </span>
            </button>
            <button type="button" class="h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium shrink-0 whitespace-nowrap" @click="pick115(row.set)">
              选目录
            </button>
          </div>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div>
            <div class="text-sm font-medium text-ink">归档分类库 SHA1 指纹索引</div>
            <div class="text-xs text-ink-muted mt-0.5">
              当前已收录 <span class="font-mono num-tabular text-ink">{{ outputIdxStats.indexed_count || 0 }}</span> 条文件指纹，后续归档增量更新
            </div>
          </div>
          <button
            type="button"
            :disabled="outputIdxSyncing"
            class="shrink-0 h-8 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium whitespace-nowrap transition-colors disabled:opacity-50"
            @click="emit('sync-index')"
          >
            {{ outputIdxSyncing ? '同步中...' : '同步指纹索引' }}
          </button>
        </div>
      </section>

      <section class="loom-panel rounded-xl divide-y divide-[var(--border-subtle)] overflow-hidden">
        <div class="px-4 py-3 bg-subtle/40 flex items-center justify-between gap-2">
          <div>
            <h3 class="text-sm font-semibold text-ink">NAS 本地挂载与暂存路径</h3>
            <p class="text-xs text-ink-muted mt-0.5">单挂 /media 总目录即可一键初始化本地工作目录</p>
          </div>
          <button
            type="button"
            :disabled="initLocalBusy"
            class="shrink-0 h-8 px-3 rounded-lg bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-semibold whitespace-nowrap transition-colors disabled:opacity-50"
            @click="initLocalDirs"
          >
            {{ initLocalBusy ? '创建中...' : '一键初始化本地目录' }}
          </button>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div>
            <div class="text-sm font-medium text-ink">NAS 媒体总目录</div>
            <div class="text-xs text-ink-muted mt-0.5">容器内父级总目录（默认 /media），本地浏览与监控限制在此范围内</div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto">
            <input v-model="form.local.media_root" placeholder="/media" class="flex-1 sm:w-44 h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
            <button type="button" class="h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium shrink-0" @click="openLocalBrowser(form.local.media_root, (p) => (form.local.media_root = p))">
              浏览
            </button>
          </div>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div>
            <div class="text-sm font-medium text-ink">本地 7-Zip 暂存盘</div>
            <div class="text-xs text-ink-muted mt-0.5">流式拉取与本地解压临时工作区（默认 /work），完成后自动清理</div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto">
            <input v-model="form.local.work_dir" placeholder="/work" class="flex-1 sm:w-44 h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
            <button type="button" class="h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium shrink-0" @click="openLocalBrowser(form.local.work_dir, (p) => (form.local.work_dir = p))">
              浏览
            </button>
          </div>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div>
            <div class="text-sm font-medium text-ink">本地解压输出目录（选填）</div>
            <div class="text-xs text-ink-muted mt-0.5">留空时优先落盘到 /media/解压输出，未挂载则回退至 /data/extracted</div>
          </div>
          <div class="flex gap-2 w-full sm:w-auto">
            <input v-model="form.local.extract_output" placeholder="/media/解压输出" class="flex-1 sm:w-44 h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
            <button type="button" class="h-9 px-3 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium shrink-0" @click="openLocalBrowser(form.local.extract_output || form.local.media_root, (p) => (form.local.extract_output = p))">
              浏览
            </button>
          </div>
        </div>

        <div class="p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
          <div>
            <div class="text-sm font-medium text-ink">暂存盘最小剩余空间阈值（GB）</div>
            <div class="text-xs text-ink-muted mt-0.5">本地 7-Zip 解压前自动检查剩余空间，低于此值将拒绝执行</div>
          </div>
          <input v-model.number="form.local.min_free_space_gb" type="number" min="1" max="1024" class="w-24 h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
        </div>
      </section>
    </div>

    <!-- 4. Unified Monitored Sources -->
    <section class="loom-panel rounded-xl overflow-hidden">
      <div class="px-4 py-3 bg-subtle/40 border-b border-subtle">
        <h3 class="text-sm font-semibold text-ink">自动监控目录（115 云端 + NAS 本地）</h3>
        <p class="text-xs text-ink-muted mt-0.5">集中管理所有需要扫描与监控的 115 目录和 NAS 本地挂载目录</p>
      </div>
      <div class="p-4 space-y-3">
        <div class="grid grid-cols-1 sm:grid-cols-12 gap-2">
          <select v-model="newSrc.kind" class="sm:col-span-3 h-9 px-2.5 rounded-lg text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" @change="newSrc.target = ''">
            <option value="cloud_115">115 云端目录</option>
            <option value="local_dir">NAS 本地挂载目录</option>
          </select>
          <input v-model="newSrc.name" placeholder="来源名称（如 离线收件箱）" class="sm:col-span-3 h-9 px-3 rounded-lg text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
          <div class="sm:col-span-4 flex gap-1.5">
            <input v-model="newSrc.target" :placeholder="newSrc.kind === 'local_dir' ? '/media/downloads' : '115 目录 CID'" class="flex-1 min-w-0 h-9 px-3 rounded-lg font-mono text-xs bg-subtle/60 border border-subtle focus:bg-surface focus:outline-none focus:border-accent" />
            <button v-if="newSrc.kind === 'cloud_115'" type="button" class="shrink-0 h-9 px-2.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium" @click="pick115((f) => { newSrc.target = f.cid; if (!newSrc.name) newSrc.name = f.name })">
              选目录
            </button>
            <button v-else type="button" class="shrink-0 h-9 px-2.5 rounded-lg border border-subtle bg-surface hover:border-strong text-xs font-medium" @click="openLocalBrowser(form.local.media_root, (p) => { newSrc.target = p; if (!newSrc.name) newSrc.name = p.split('/').filter(Boolean).pop() || p })">
              浏览
            </button>
          </div>
          <button type="button" class="sm:col-span-2 h-9 px-3 rounded-lg bg-accent/10 text-accent hover:bg-accent hover:text-accent-fg text-xs font-semibold transition-colors" @click="addSourceItem">
            + 添加
          </button>
        </div>

        <div v-if="!form.sources.length" class="py-6 text-center text-xs text-ink-muted rounded-lg border border-dashed border-subtle">
          暂无自动监控目录，可在上方添加 115 云端或 NAS 本地目录。
        </div>
        <div v-else class="divide-y divide-[var(--border-subtle)] rounded-lg border border-subtle overflow-hidden">
          <div v-for="(s, idx) in form.sources" :key="s.id || idx" class="px-3.5 py-2.5 flex items-center justify-between gap-3 bg-surface">
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2">
                <span class="px-1.5 py-0.5 rounded text-[11px] font-medium" :class="s.kind === 'local_dir' ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' : 'bg-accent/10 text-accent'">
                  {{ s.kind === 'local_dir' ? 'NAS 本地' : '115 云端' }}
                </span>
                <span class="text-xs font-semibold text-ink truncate">{{ s.name }}</span>
              </div>
              <div class="text-xs font-mono text-ink-muted truncate mt-0.5" :title="s.target">
                {{ s.kind === 'cloud_115' ? displayCIDName(s.target, '', s.target) : s.target }}
              </div>
            </div>
            <div class="flex items-center gap-2.5 shrink-0">
              <ToggleSwitch v-model="s.enabled" :aria-label="`启用监控 ${s.name}`" />
              <button type="button" class="px-2 py-1 text-xs rounded-md text-red-600 dark:text-red-400 hover:bg-red-500/10 transition-colors" @click="removeSourceItem(idx)">
                删除
              </button>
            </div>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

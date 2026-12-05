<script setup>
import { ref, watch, onUnmounted } from 'vue'
import { api } from '../api/client'

const props = defineProps({ open: Boolean, initialCid: { type: String, default: '0' } })
const emit = defineEmits(['close', 'select'])

const cid = ref('0')
const pathParts = ref([])
const folders = ref([])
const query = ref('')
const loading = ref(false)
const errMsg = ref('')
const stack = ref([])
let reqSeq = 0

async function load(targetCid, reset = false) {
  const seq = ++reqSeq
  if (reset) stack.value = []
  cid.value = /^\d+$/.test(String(targetCid || '')) ? String(targetCid) : '0'
  query.value = ''
  loading.value = true
  errMsg.value = ''
  try {
    const res = await api(`/api/v1/p115/folders?cid=${encodeURIComponent(cid.value)}`)
    if (seq !== reqSeq) return
    pathParts.value = res.path || []
    folders.value = res.folders || []
  } catch (e) {
    if (seq !== reqSeq) return
    errMsg.value = e.message || String(e)
    folders.value = []
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

watch(() => props.open, (v) => {
  document.body.style.overflow = v ? 'hidden' : ''
  if (v) load(props.initialCid || '0', true)
})
onUnmounted(() => { document.body.style.overflow = '' })

function enter(f) {
  stack.value.push(cid.value)
  load(f.cid, false)
}
function goUp() {
  const prev = stack.value.pop() || '0'
  load(prev, false)
}
</script>

<template>
  <div v-if="open" class="fixed inset-0 z-50 flex items-start justify-center bg-slate-950/50 backdrop-blur-sm p-4 pt-8 overflow-y-auto overscroll-contain" @click.self="emit('close')">
    <div class="w-full max-w-lg rounded-2xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 shadow-2xl overflow-hidden flex flex-col">
      <div class="flex items-center justify-between px-5 py-3.5 border-b border-slate-200 dark:border-slate-800">
        <h3 class="font-bold text-base">浏览 115 网盘目录</h3>
        <button class="px-3 py-1.5 text-xs font-semibold rounded-lg border border-slate-200 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800" @click="emit('close')">关闭</button>
      </div>
      <div class="px-5 py-2.5 bg-slate-50 dark:bg-slate-800/60 border-b border-slate-200 dark:border-slate-800 text-xs flex items-center gap-2 flex-wrap">
        <button class="text-accent font-semibold hover:underline" @click="load('0', true)">115 根目录</button>
        <template v-for="(seg, idx) in pathParts" :key="idx">
          <span class="text-slate-400">/</span><span class="break-all">{{ seg }}</span>
        </template>
      </div>
      <div class="px-5 pt-3">
        <input v-model="query" placeholder="筛选当前目录子文件夹..." class="w-full h-10 px-3 rounded-lg text-base md:text-sm border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-950 outline-none focus:border-accent" />
      </div>
      <div class="p-4 space-y-1.5 max-h-80 overflow-y-auto overscroll-contain min-h-[200px]">
        <div v-if="loading" class="py-12 text-center text-sm text-slate-400">正在读取 115 目录...</div>
        <div v-else-if="errMsg" class="py-8 text-center text-sm text-rose-500">{{ errMsg }}</div>
        <div v-else-if="!folders.length" class="py-10 text-center text-sm text-slate-400">当前目录下没有子文件夹，可直接选择当前目录。</div>
        <div v-for="f in folders.filter(x => !query || x.name.toLowerCase().includes(query.toLowerCase()))" :key="f.cid"
             class="flex items-center justify-between gap-2 px-3 py-2 rounded-xl border border-slate-200 dark:border-slate-800 hover:border-accent">
          <button class="flex-1 min-w-0 text-left font-medium text-sm truncate" @click="enter(f)">📁 {{ f.name }}</button>
          <button class="shrink-0 px-2.5 py-1 text-xs font-semibold rounded-lg bg-slate-100 dark:bg-slate-800 hover:bg-accent hover:text-white transition" @click="emit('select', f); emit('close')">选择</button>
        </div>
      </div>
      <div class="px-5 py-3 border-t border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-800/50 flex items-center justify-between gap-2">
        <span class="text-xs text-slate-500 font-mono">CID: {{ cid }}</span>
        <div class="flex gap-2">
          <button v-if="cid !== '0'" class="px-3 py-1.5 text-xs font-semibold rounded-lg border border-slate-200 dark:border-slate-700" @click="goUp">↑ 上级</button>
          <button class="px-3.5 py-1.5 text-xs font-semibold rounded-lg bg-accent text-white hover:bg-accent-hover" @click="emit('select', { cid, name: pathParts[pathParts.length - 1] || '115 根目录' }); emit('close')">选择当前目录</button>
        </div>
      </div>
    </div>
  </div>
</template>

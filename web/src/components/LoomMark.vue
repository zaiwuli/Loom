<script setup>
defineProps({
  size: { type: [Number, String], default: 36 }
})
</script>

<template>
  <img
    src="/icon-192.png?v=5"
    alt="织机"
    :width="size"
    :height="size"
    :style="{ width: `${size}px`, height: `${size}px` }"
    class="shrink-0 rounded-[22%] object-cover shadow-sm ring-1 ring-black/10 dark:ring-white/15 select-none"
    draggable="false"
  />
</template>

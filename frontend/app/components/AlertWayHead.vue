<script setup lang="ts">
// The head of every channel panel: what the channel does and whether it is set
// up. The switch that starts and pauses it lives in the channel list, beside the
// channel's own name.
const props = defineProps<{
  title: string
  on: boolean
  paused: boolean
}>()

const state = computed(() => {
  if (!props.on) return { label: 'Not configured', cls: 'badge-secondary' }
  return props.paused
    ? { label: 'Paused', cls: 'badge-warning' }
    : { label: 'Ready', cls: 'badge-success' }
})
</script>

<template>
  <div class="flex flex-wrap items-start justify-between gap-2">
    <div class="min-w-0">
      <h3 class="text-base font-bold tracking-tight">{{ title }}</h3>
      <p class="mt-1 max-w-xl text-sm leading-relaxed text-base-content/55">
        <slot />
      </p>
    </div>
    <span class="badge badge-soft badge-sm gap-1.5" :class="state.cls">
      <span class="badge-dot" />{{ state.label }}
    </span>
  </div>
</template>

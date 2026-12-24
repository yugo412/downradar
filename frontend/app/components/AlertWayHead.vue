<script setup lang="ts">
// The head of every channel panel: what the channel does, whether it is set up,
// and the switch that pauses only this channel. The preview names the state in a
// badge; the switch sits beside it because pausing is a real action here and not
// part of saving the form.
const props = defineProps<{
  title: string
  on: boolean
  paused: boolean
  busy?: boolean
}>()

const emit = defineEmits<{ pause: [event: Event] }>()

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
    <div class="flex flex-wrap items-center gap-2.5">
      <label
        v-if="on"
        class="inline-flex cursor-pointer items-center gap-1.5 text-[11px] font-medium text-base-content/45"
      >
        <input
          type="checkbox"
          class="checkbox checkbox-xs checkbox-primary"
          :checked="!paused"
          :disabled="busy"
          :aria-label="paused ? `Start ${title}` : `Pause ${title}`"
          @change="emit('pause', $event)"
        >
        Pause
      </label>
      <span class="badge badge-soft badge-sm gap-1.5" :class="state.cls">
        <span class="badge-dot" />{{ state.label }}
      </span>
    </div>
  </div>
</template>

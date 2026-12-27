<script setup lang="ts">
// The FlyonUI alert shape used across the redesigned pages: a soft tinted box
// with a tabler icon on the left beside a title and a body. The icon class is
// the local mask fallback in main.css, so no icon font or CDN is needed.
const props = withDefaults(
  defineProps<{
    tone?: 'primary' | 'success' | 'error' | 'warning' | 'info'
    title?: string
    role?: 'alert' | 'status'
    compact?: boolean
  }>(),
  { tone: 'info', role: 'alert', compact: false },
)

const icon = computed(() => {
  if (props.tone === 'success') return 'icon-[tabler--check]'
  if (props.tone === 'info' || props.tone === 'primary') return 'icon-[tabler--info]'
  return 'icon-[tabler--alert-triangle]'
})
</script>

<template>
  <div
    :role="props.role"
    class="alert alert-soft flex items-start gap-4"
    :class="[`alert-${props.tone}`, props.compact ? 'py-3' : '']"
  >
    <span :class="icon" class="size-6 shrink-0" aria-hidden="true" />
    <div class="flex min-w-0 flex-col gap-1">
      <h5 v-if="props.title" class="text-lg font-semibold">{{ props.title }}</h5>
      <div class="min-w-0 text-sm leading-relaxed break-words text-base-content/60">
        <slot />
      </div>
    </div>
  </div>
</template>

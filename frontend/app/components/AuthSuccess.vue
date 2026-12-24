<script setup lang="ts">
// The answer a credentials form gives when it has nothing more to ask: a soft
// green panel with a title, a sentence and, where the next step has a page, a
// link under it.
defineProps<{ title: string }>()
</script>

<template>
  <div class="alert alert-soft alert-success flex items-start gap-4" role="status">
    <AppIcon name="circle-check" class="size-6 shrink-0 text-success" />
    <div class="flex min-w-0 flex-col gap-1 text-sm">
      <h5 class="text-lg font-semibold">{{ title }}</h5>
      <p class="text-sm leading-relaxed text-base-content/60">
        <slot name="body" />
      </p>
      <slot name="action" />
    </div>
  </div>
</template>

<script setup lang="ts">
withDefaults(defineProps<{ title: string; description?: string; icon?: string }>(), {
  description: '',
  icon: 'info',
})
</script>

<template>
  <div class="empty-state rounded-2xl px-6 py-16 text-center">
    <span
      class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
    >
      <AppIcon :name="icon" class="size-6" />
    </span>
    <h3 class="mt-4 text-base font-bold tracking-tight">{{ title }}</h3>
    <p v-if="description" class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
      {{ description }}
    </p>
    <div v-if="$slots.default" class="mt-5 flex flex-wrap items-center justify-center gap-2">
      <slot />
    </div>
  </div>
</template>

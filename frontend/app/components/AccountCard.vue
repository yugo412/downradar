<script setup lang="ts">
// One settings card: a title row with the optional description and badge, then
// the body the page puts under it. `compact` is the sidebar version.
withDefaults(
  defineProps<{ title: string; description?: string; compact?: boolean; icon?: string }>(),
  { description: '', compact: false, icon: '' },
)
</script>

<template>
  <section class="rounded-2xl border border-base-300 bg-base-100 shadow-sm">
    <div
      class="flex flex-wrap justify-between gap-3 border-b border-base-300/70"
      :class="compact ? 'items-center px-4 py-3.5' : 'items-start px-5 py-4'"
    >
      <div class="flex min-w-0 items-center gap-2">
        <span
          v-if="icon"
          class="grid size-6 shrink-0 place-items-center rounded-md bg-primary/10 text-primary"
        >
          <AppIcon :name="icon" class="size-3.5" />
        </span>
        <div class="min-w-0">
          <h2 class="text-sm font-bold tracking-tight">{{ title }}</h2>
          <p
            v-if="description"
            class="mt-1 text-xs leading-relaxed text-base-content/50"
          >
            {{ description }}
          </p>
        </div>
      </div>
      <slot name="badge" />
    </div>
    <slot />
  </section>
</template>

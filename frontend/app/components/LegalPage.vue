<script setup lang="ts">
withDefaults(defineProps<{ title: string; updated: string; icon?: string }>(), {
  icon: 'info',
})
</script>

<template>
  <div>
    <div class="border-b border-base-300/70 bg-base-100/65">
      <div class="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <nav
          class="breadcrumbs overflow-x-auto py-2.5 text-xs text-base-content/45"
          aria-label="Breadcrumb"
        >
          <ul class="flex items-center gap-1 whitespace-nowrap">
            <li>
              <NuxtLink
                to="/"
                class="inline-flex items-center gap-1.5 transition-colors hover:text-primary"
              >
                <AppIcon name="activity" class="size-3.5" />Overview
              </NuxtLink>
            </li>
            <li class="text-base-content/20">
              <AppIcon name="chevron-right" class="size-3.5" />
            </li>
            <li aria-current="page" class="font-medium text-base-content/70">{{ title }}</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="flex min-w-0 items-start gap-3">
        <span
          class="grid size-11 shrink-0 place-items-center rounded-2xl bg-primary/10 text-primary"
        >
          <AppIcon :name="icon" class="size-5" />
        </span>
        <div class="min-w-0">
          <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
            {{ title }}
          </h1>
        </div>
      </div>

      <article class="mt-6 rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6 lg:p-8">
        <div class="space-y-8 text-sm leading-relaxed text-base-content/60">
          <slot />
        </div>
        <p class="mt-10 border-t border-base-300/70 pt-4 text-xs text-base-content/45">
          Last updated: {{ updated }}
        </p>
      </article>
    </div>
  </div>
</template>

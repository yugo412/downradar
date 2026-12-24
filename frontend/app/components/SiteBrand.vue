<script setup lang="ts">
// The brand block, shared by the normal layout, the navbar and the error page,
// which cannot use app.vue because it replaces it.
const { siteName } = useRuntimeConfig().public
</script>

<template>
  <NuxtLink
    to="/"
    class="flex min-w-0 shrink-0 items-center gap-2.5"
    :aria-label="`${siteName} home`"
  >
    <span class="brand-mark" aria-hidden="true">
      <svg viewBox="0 0 64 64" class="h-full w-full" aria-hidden="true">
        <circle cx="32" cy="32" r="20" fill="none" stroke="#ffffff" stroke-opacity=".24" stroke-width="3" />
        <circle cx="32" cy="32" r="12.5" fill="none" stroke="#ffffff" stroke-opacity=".62" stroke-width="3.5" />
        <circle cx="32" cy="32" r="6" fill="#ffffff" />
        <circle cx="45.5" cy="18.5" r="3" fill="#DBEAFE" />
      </svg>
    </span>
    <span class="flex min-w-0 flex-col">
      <span class="text-[1.08rem] font-bold leading-none tracking-tight">{{ siteName }}</span>
      <span
        class="mt-1 hidden whitespace-nowrap text-[0.65rem] font-medium leading-none text-base-content/50 sm:block lg:max-xl:hidden"
      >
        Official status pages, aggregated
      </span>
    </span>
  </NuxtLink>
</template>

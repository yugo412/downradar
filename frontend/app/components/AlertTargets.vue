<script setup lang="ts">
import type { ComponentStatus } from '~/types/api'

// What an alert watches: the vendor's own status, the components of it, or both.
// The bell's dialog and the alert page show the same list, so it lives here once
// rather than being kept in step in two places.
//
// A status page can report hundreds of components, so the list is searchable and
// has a scroll box of its own; the search runs in the browser, because the list
// is already on the page and filtering it costs no request.
const props = defineProps<{
  slug: string
  name: string
  status: string
  components: ComponentStatus[]
  // A component is a subscriber's: a visitor without an account gets one alert,
  // and that is a whole service, so the boxes are there to be seen rather than
  // ticked.
  guest?: boolean
  // Whether the list is the last thing in a flex column that has a height of its
  // own, which is how the dialog sizes it, or a box with a cap, which is how a
  // page does.
  fill?: boolean
}>()

const whole = defineModel<boolean>('whole', { required: true })
const picked = defineModel<string[]>('picked', { required: true })

const search = ref('')

const needle = computed(() => search.value.trim().toLowerCase())
const matched = computed(() => {
  if (!needle.value) return props.components
  return props.components.filter(
    (c) =>
      c.name.toLowerCase().includes(needle.value) ||
      (c.group ?? '').toLowerCase().includes(needle.value),
  )
})
</script>

<template>
  <div class="flex min-h-0 flex-col">
    <div class="relative">
      <span class="pointer-events-none absolute top-1/2 left-3 z-10 -translate-y-1/2 text-base-content/35">
        <AppIcon name="search" class="size-4" />
      </span>
      <input
        v-model="search"
        type="search"
        aria-label="Search components to watch"
        placeholder="Search components (try “EC2” or “Storage”)"
        class="input input-bordered h-9 w-full pl-9 text-sm"
      >
    </div>

    <div
      class="mt-3 min-h-0 space-y-0.5 overflow-auto pe-1"
      :class="props.fill ? 'flex-1' : 'max-h-72'"
    >
      <label class="target-row" :class="props.guest ? 'cursor-default opacity-70' : ''">
        <input
          v-model="whole"
          type="checkbox"
          class="checkbox checkbox-sm checkbox-primary"
          :disabled="props.guest"
        >
        <span class="min-w-0 flex-1">
          <span class="block text-sm font-medium">The whole service</span>
          <span class="block text-[11px] text-base-content/40">
            Any status change for {{ props.name }}, in either direction
          </span>
        </span>
        <StatusBadge :status="props.status" size="xs" />
      </label>

      <p v-if="props.guest" class="px-2 py-2 text-xs leading-relaxed text-base-content/50">
        Components are for
        <NuxtLink :to="`/login?next=/${props.slug}`" class="font-semibold text-primary hover:underline">subscribers</NuxtLink>.
        Sign in to follow one, or watch the whole service from here.
      </p>

      <label
        v-for="component in matched"
        :key="component.sourceId"
        class="target-row"
        :class="props.guest ? 'cursor-default opacity-60' : ''"
      >
        <input
          v-model="picked"
          type="checkbox"
          class="checkbox checkbox-sm checkbox-primary"
          :value="component.sourceId"
          :disabled="props.guest"
        >
        <span class="min-w-0 flex-1">
          <span class="block text-sm">{{ component.name }}</span>
          <span v-if="component.group" class="block text-[11px] text-base-content/40">
            {{ component.group }}
          </span>
        </span>
        <StatusBadge :status="component.status" size="xs" />
      </label>

      <p v-if="!matched.length" class="px-2 py-4 text-xs text-base-content/45">
        <template v-if="!components.length">This service reports no components yet.</template>
        <template v-else>No component matches that search.</template>
      </p>
    </div>
  </div>
</template>

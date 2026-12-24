<script setup lang="ts">
import type { AdminProfile } from '~/types/api'

const props = withDefaults(
  defineProps<{
    profiles: AdminProfile[]
    modelValue: string
    // A profile can be selected from another list, such as the default picker
    // showing a single-vendor profile that is not in its own list.
    current?: AdminProfile
    searchLabel?: string
  }>(),
  { current: undefined, searchLabel: 'Search profiles' },
)

const emit = defineEmits<{
  'update:modelValue': [value: string]
}>()

const selected = computed(
  () => props.current ?? props.profiles.find((p) => p.name === props.modelValue),
)

// The names are short and the list can grow, so the search is what keeps two
// profiles with similar names apart.
const search = ref('')
const searchInput = ref<HTMLInputElement | null>(null)
const menu = ref<HTMLDetailsElement | null>(null)

const filtered = computed(() => {
  const query = search.value.trim().toLowerCase()
  if (!query) return props.profiles
  return props.profiles.filter((p) =>
    `${p.name} ${p.kind} ${p.description ?? ''}`.toLowerCase().includes(query),
  )
})

function choose(name: string) {
  emit('update:modelValue', name)
  search.value = ''
  menu.value?.removeAttribute('open')
}

// A fresh search each time the menu opens, and the input in reach without a
// second click.
function onToggle(event: Event) {
  if (!(event.target as HTMLDetailsElement).open) return
  search.value = ''
  nextTick(() => searchInput.value?.focus())
}
</script>

<template>
  <!-- A native select cannot show what each profile reads, and that one line is
       the whole difference between two of them. The list is a dropdown of its
       own for that reason. -->
  <details ref="menu" class="relative w-full" @toggle="onToggle">
    <summary
      class="flex h-10 w-full cursor-pointer items-center justify-between gap-2 rounded-lg border border-base-300 bg-base-100 px-3 text-sm"
      :class="selected ? 'text-base-content' : 'text-base-content/45'"
    >
      <span class="min-w-0 truncate">
        {{ selected ? `${selected.name} (${selected.kind})` : 'Not chosen yet' }}
      </span>
      <AppIcon name="chevron-down" class="size-3.5 shrink-0 text-base-content/35" />
    </summary>
    <div
      class="absolute top-full right-0 left-0 z-30 mt-2 rounded-xl border border-base-300 bg-base-100 p-1.5 shadow-xl"
    >
      <input
        ref="searchInput"
        v-model="search"
        type="search"
        class="input mb-1.5 h-9 w-full text-xs"
        :placeholder="searchLabel"
        :aria-label="searchLabel"
        @keydown.enter.prevent
        @keydown.esc.prevent="menu?.removeAttribute('open')"
      />
      <div class="max-h-72 overflow-y-auto">
        <p v-if="selected?.description" class="px-2.5 py-1.5 text-[11px] leading-relaxed text-base-content/45">
          {{ selected.description }}
        </p>
        <button
          v-if="!search.trim()"
          type="button"
          class="flex w-full items-center rounded-lg px-2.5 py-2 text-left text-xs font-medium hover:bg-base-200"
          @click="choose('')"
        >
          Not chosen yet
        </button>
        <button
          v-for="p in filtered"
          :key="p.name"
          type="button"
          class="flex w-full flex-col items-start rounded-lg px-2.5 py-2 text-left hover:bg-base-200"
          :class="p.name === modelValue ? 'bg-primary/8' : ''"
          :aria-pressed="p.name === modelValue"
          @click="choose(p.name)"
        >
          <span class="font-mono text-xs font-semibold">{{ p.name }} ({{ p.kind }})</span>
          <span v-if="p.description" class="mt-0.5 text-[11px] leading-relaxed text-base-content/45">
            {{ p.description }}
          </span>
        </button>
        <p
          v-if="search.trim() && !filtered.length"
          class="px-2.5 py-3 text-xs text-base-content/45"
        >
          No profile matches that search.
        </p>
      </div>
    </div>
  </details>
</template>

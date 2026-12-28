<script setup lang="ts">
import type { AdminService } from '~/types/api'

// Searching the catalogue is the management list's job already, so this picker
// reuses it rather than adding another search endpoint. Two letters is enough to
// keep the answer small: an empty field would otherwise return every service.
const props = defineProps<{ groupId: number }>()

const emit = defineEmits<{ select: [service: AdminService] }>()

const query = ref('')
const results = ref<AdminService[]>([])
const loading = ref(false)
const error = ref('')

let timer: ReturnType<typeof setTimeout> | undefined
let request = 0

const matches = computed(() =>
  results.value
    .filter((service) => service.kind !== 'monitor')
    .filter((service) => service.groupId !== props.groupId)
    .slice(0, 8),
)

function onInput(event: Event) {
  const value = (event.target as HTMLInputElement).value
  query.value = value
  clearTimeout(timer)

  const term = value.trim()
  if (term.length < 2) {
    results.value = []
    loading.value = false
    error.value = ''
    return
  }
  timer = setTimeout(() => search(term), 250)
}

async function search(term: string) {
  const id = ++request
  loading.value = true
  error.value = ''

  try {
    const res = await $fetch<{ services: AdminService[] }>(
      `/api/v1/services?filter=published&q=${encodeURIComponent(term)}`,
    )
    if (id !== request) return
    results.value = res.services
  } catch (err) {
    if (id !== request) return
    error.value = apiError(err, 'Could not search the services.')
    results.value = []
  } finally {
    if (id === request) loading.value = false
  }
}

function choose(service: AdminService) {
  emit('select', service)
  query.value = ''
  results.value = []
}

onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <div class="relative">
    <label class="block w-full text-xs font-semibold text-base-content/65">
      Add a service
      <input
        :value="query"
        type="search"
        class="input mt-1.5 h-10 w-full text-sm"
        placeholder="Search a service by name"
        autocomplete="off"
        @input="onInput"
      />
    </label>

    <div
      v-if="query.trim().length >= 2"
      class="absolute top-full z-20 mt-2 max-h-80 w-full overflow-y-auto rounded-xl border border-base-300 bg-base-100 p-1.5 shadow-xl"
    >
      <p v-if="loading" class="flex items-center gap-2 px-2.5 py-2 text-xs text-base-content/45">
        <span class="loading loading-spinner loading-xs" />
        Searching…
      </p>
      <p v-else-if="error" class="px-2.5 py-2 text-xs text-error">{{ error }}</p>
      <p v-else-if="!matches.length" class="px-2.5 py-2 text-xs text-base-content/45">
        No service matches “{{ query.trim() }}”.
      </p>
      <template v-else>
        <button
          v-for="service in matches"
          :key="service.slug"
          type="button"
          class="flex w-full items-center gap-3 rounded-lg px-2.5 py-2 text-left hover:bg-base-200"
          @click="choose(service)"
        >
          <VendorLogo :src="service.logoUrl" :name="service.name" :size="24" />
          <span class="min-w-0 flex-1">
            <span class="block truncate text-xs font-semibold">
              {{ serviceDisplayName(service) }}
              <span v-if="service.region" class="suggestion-code ml-1">{{ service.region }}</span>
            </span>
            <span v-if="service.groupName" class="mt-0.5 block text-[11px] text-base-content/45">
              In {{ service.groupName }}
            </span>
          </span>
        </button>
      </template>
    </div>
  </div>
</template>

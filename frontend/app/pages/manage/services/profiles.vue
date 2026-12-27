<script setup lang="ts">
import type { StaffProfile } from '~/types/api'

definePageMeta({ middleware: 'staff', ssr: false })

useSeoMeta({ title: 'Profiles', robots: 'noindex, nofollow' })

const profiles = ref<StaffProfile[]>([])
const loading = ref(true)
const error = ref('')

type SortKey = 'name' | 'services'
const sortKey = ref<SortKey>('name')
const sortDir = ref<'asc' | 'desc'>('asc')

// A header sorts by itself first; clicking it again turns the list around. The
// count starts at the largest, since the question it answers is what is in use.
function sortBy(key: SortKey) {
  if (sortKey.value === key) {
    sortDir.value = sortDir.value === 'asc' ? 'desc' : 'asc'
    return
  }
  sortKey.value = key
  sortDir.value = key === 'services' ? 'desc' : 'asc'
}

const sorted = computed(() => {
  const direction = sortDir.value === 'asc' ? 1 : -1
  return [...profiles.value].sort((a, b) => {
    if (sortKey.value === 'services' && a.services !== b.services) {
      return (a.services - b.services) * direction
    }
    return a.name.localeCompare(b.name) * direction
  })
})

const search = ref('')
const matched = computed(() => {
  const query = search.value.trim().toLowerCase()
  if (!query) return sorted.value
  return sorted.value.filter((profile) =>
    [profile.name, profile.kind, profile.description ?? '', profile.endpoint ?? '']
      .join(' ')
      .toLowerCase()
      .includes(query),
  )
})

function sortArrow(key: SortKey): string {
  if (sortKey.value !== key) return '↕'
  return sortDir.value === 'asc' ? '↑' : '↓'
}

// The intervals are in seconds; a whole number of minutes is how they are set.
function interval(seconds: number): string {
  if (!seconds) return 'Not set'
  return seconds % 60 === 0 ? `${seconds / 60} min` : `${seconds} s`
}

onMounted(async () => {
  try {
    const res = await $fetch<{ profiles: StaffProfile[] }>('/api/v1/staff/profiles')
    profiles.value = res.profiles
  } catch (err) {
    error.value = apiError(err, 'Could not load the profiles.')
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <div>
    <div class="border-b border-base-300/70 bg-base-100/65">
      <div class="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <nav class="breadcrumbs overflow-x-auto py-2.5 text-xs text-base-content/45" aria-label="Breadcrumb">
          <ul class="flex items-center gap-1 whitespace-nowrap">
            <li>
              <NuxtLink to="/" class="inline-flex items-center gap-1.5 transition-colors hover:text-primary">
                <AppIcon name="activity" class="size-3.5" />Overview
              </NuxtLink>
            </li>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li><NuxtLink to="/manage/services" class="transition-colors hover:text-primary">Admin</NuxtLink></li>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li aria-current="page" class="font-medium text-base-content/70">Profiles</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="min-w-0">
        <div class="flex items-center gap-2.5">
          <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
            <AppIcon name="code" class="size-5" />
          </span>
          <div>
            <div class="flex flex-wrap items-center gap-2">
              <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">Profiles</h1>
              <span class="badge badge-soft badge-primary badge-sm">Admin</span>
            </div>
            <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
              Every adapter profile in <code class="font-mono">services.yaml</code>, and how many
              services run on each one. Read-only: the file is where a profile is declared or changed.
            </p>
          </div>
        </div>
      </div>

      <AlertBox v-if="error" tone="error" title="Could not load the profiles" class="mt-6">
        {{ error }}
      </AlertBox>
      <p v-else-if="loading" class="flex justify-center py-16">
        <span class="loading loading-spinner" />
      </p>

      <template v-else>
        <section class="mt-6 rounded-2xl border border-base-300 bg-base-100 p-3.5 shadow-sm sm:p-4" aria-label="Profile filters">
          <label class="relative block sm:max-w-sm">
            <span class="pointer-events-none absolute top-1/2 left-3 z-10 -translate-y-1/2 text-base-content/35">
              <AppIcon name="search" class="size-4" />
            </span>
            <input
              v-model="search"
              type="search"
              class="input h-10 w-full pl-9 text-sm"
              placeholder="Search by profile, kind, or endpoint"
              aria-label="Search profiles"
              autocomplete="off"
            />
          </label>
        </section>

        <section class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm" aria-labelledby="profiles-table-title">
          <div class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5">
            <div class="min-w-0">
              <h2 id="profiles-table-title" class="text-sm font-bold tracking-tight">Adapter profiles</h2>
              <p class="mt-0.5 text-[11px] text-base-content/45">Read-only, declared in services.yaml.</p>
            </div>
            <p class="text-xs font-medium text-base-content/45" aria-live="polite">
              Showing {{ matched.length }} of {{ profiles.length }} profiles
            </p>
          </div>

          <div v-if="!matched.length" class="px-6 py-16 text-center">
            <span class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm">
              <AppIcon name="search" class="size-6" />
            </span>
            <h3 class="mt-4 text-base font-bold tracking-tight">No profiles match</h3>
            <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
              Try a different name, kind, or endpoint.
            </p>
          </div>

          <div v-else class="overflow-x-auto">
            <table class="admin-table w-full text-left">
              <thead>
                <tr>
                  <th scope="col" class="min-w-[15rem]" :aria-sort="sortKey === 'name' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'">
                    <button type="button" class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary" @click="sortBy('name')">
                      Profile <span class="sort-indicator" aria-hidden="true">{{ sortArrow('name') }}</span>
                    </button>
                  </th>
                  <th scope="col" class="hidden min-w-[7rem] sm:table-cell">Kind</th>
                  <th scope="col" class="min-w-[6rem]" :aria-sort="sortKey === 'services' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'">
                    <button type="button" class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary" @click="sortBy('services')">
                      Services <span class="sort-indicator" aria-hidden="true">{{ sortArrow('services') }}</span>
                    </button>
                  </th>
                  <th scope="col" class="hidden min-w-[6rem] md:table-cell">Detection</th>
                  <th scope="col" class="hidden min-w-[6rem] md:table-cell">Picker</th>
                  <th scope="col" class="hidden min-w-[12rem] xl:table-cell">Endpoint</th>
                  <th scope="col" class="hidden min-w-[8rem] lg:table-cell">Poll / active</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-base-300/55">
                <tr v-for="p in matched" :key="p.name">
                  <td>
                    <p class="font-semibold text-base-content">{{ p.name }}</p>
                    <p v-if="p.description" class="mt-0.5 max-w-md text-[11px] text-base-content/40">{{ p.description }}</p>
                  </td>
                  <td class="hidden sm:table-cell"><code class="font-mono text-[11px] text-base-content/55">{{ p.kind }}</code></td>
                  <td class="tabular-nums"><span class="badge badge-soft badge-secondary badge-sm">{{ p.services }}</span></td>
                  <td class="hidden md:table-cell">
                    <span class="badge badge-soft badge-xs" :class="p.detect ? 'badge-success' : 'badge-secondary'">
                      {{ p.detect ? 'In queue' : 'none' }}
                    </span>
                  </td>
                  <td class="hidden md:table-cell">
                    <span class="badge badge-soft badge-xs" :class="p.visible ? 'badge-success' : 'badge-warning'">
                      {{ p.visible ? 'Shown' : 'Hidden' }}
                    </span>
                  </td>
                  <td class="hidden max-w-[18rem] xl:table-cell">
                    <span class="block truncate font-mono text-[11px] text-base-content/50">{{ p.endpoint || 'none' }}</span>
                  </td>
                  <td class="hidden whitespace-nowrap text-xs text-base-content/55 lg:table-cell">
                    {{ interval(p.pollIntervalSeconds) }} / {{ interval(p.activeIntervalSeconds) }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>
      </template>
    </div>
  </div>
</template>

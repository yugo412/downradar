<script setup lang="ts">
import type { GroupDetail, GroupSummary } from '~/types/api'

const requestFetch = useRequestFetch()
const { canManageServices } = useAuth()

useSeoMeta({
  title: 'Groups',
  description: 'The provider groups DownRadar tracks and the state of the services in each one.',
})

const { data, error, pending } = await useFetch<{ groups: GroupSummary[] }>('/api/v1/groups')

// The list answer carries the name and the number of services; the status
// summary needs the services themselves, so each group is read once and folded
// into a row. A group that cannot be read still keeps its catalogue row.
const { data: overview } = await useAsyncData(
  () => 'group-overview',
  async () => {
    const groups = data.value?.groups ?? []
    return Promise.all(
      groups.map(async (summary) => {
        try {
          const res = await requestFetch<{ group: GroupDetail }>(
            `/api/v1/groups/${encodeURIComponent(summary.slug)}`,
          )
          return { summary, detail: res.group ?? null }
        } catch {
          return { summary, detail: null }
        }
      }),
    )
  },
  { watch: [data] },
)

type GroupRow = {
  summary: GroupSummary
  detail: GroupDetail | null
}

const rows = computed<GroupRow[]>(() => overview.value ?? [])

const search = ref('')
const filter = ref<'all' | 'issue' | 'ok'>('all')

const filterOptions: { value: 'all' | 'issue' | 'ok'; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'issue', label: 'Issues' },
  { value: 'ok', label: 'Operational' },
]

function counts(row: GroupRow) {
  const counts = { ok: 0, degraded: 0, outage: 0, other: 0 }
  if (!row.detail) return counts
  for (const service of row.detail.services) {
    if (service.status === 'ok') counts.ok++
    else if (service.status === 'degraded' || service.status === 'partial') counts.degraded++
    else if (service.status === 'major') counts.outage++
    else counts.other++
  }
  return counts
}

function hasIssues(row: GroupRow): boolean {
  if (!row.detail) return false
  return row.detail.services.some((service) => service.status !== 'ok')
}

const matched = computed(() => {
  const query = search.value.trim().toLowerCase()
  return rows.value.filter((row) => {
    if (filter.value === 'issue' && !hasIssues(row)) return false
    if (filter.value === 'ok' && hasIssues(row)) return false
    if (!query) return true
    return (
      row.summary.name.toLowerCase().includes(query) ||
      row.summary.slug.toLowerCase().includes(query)
    )
  })
})

function serviceCount(row: GroupRow): number {
  return row.detail?.services.length ?? row.summary.serviceCount
}

function lastChecked(row: GroupRow): string {
  let latest = ''
  let latestTime = 0
  for (const service of row.detail?.services ?? []) {
    if (!service.lastPolledAt) continue
    const time = Date.parse(service.lastPolledAt)
    if (!Number.isNaN(time) && time > latestTime) {
      latestTime = time
      latest = service.lastPolledAt
    }
  }
  return latest || row.summary.updatedAt
}

function clearFilters() {
  search.value = ''
  filter.value = 'all'
}

const hasFilters = computed(() => Boolean(search.value.trim()) || filter.value !== 'all')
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
            <li aria-current="page" class="font-medium text-base-content/70">Groups</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div class="min-w-0">
          <div class="flex items-center gap-2.5">
            <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
              <AppIcon name="layers" class="size-5" />
            </span>
            <div>
              <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                Groups
              </h1>
              <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                The provider groups DownRadar tracks, with the services in each one and their
                current state.
              </p>
            </div>
          </div>
        </div>
        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <ClientOnly>
            <NuxtLink
              v-if="canManageServices"
              to="/groups/new"
              class="btn btn-outline btn-sm h-10 gap-1.5 border-base-300 bg-base-100 px-4"
            >
              <AppIcon name="plus" class="size-4" />
              New group
            </NuxtLink>
          </ClientOnly>
          <NuxtLink to="/services" class="btn btn-primary btn-sm h-10 gap-1.5 px-4">
            All services
            <AppIcon name="arrow-right" class="size-4" />
          </NuxtLink>
        </div>
      </div>

      <div v-if="error" role="alert" class="alert alert-error mt-6">
        <span>These groups could not be loaded right now. The API may be restarting.</span>
      </div>

      <template v-else>
        <section
          class="relative mt-6 rounded-2xl border border-base-300 bg-base-100 shadow-sm"
          aria-label="Group filters"
        >
          <div class="flex flex-col gap-3 p-3.5 sm:flex-row sm:items-center sm:justify-between sm:p-4">
            <label class="relative block min-w-0 flex-1">
              <span
                class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-base-content/35"
              >
                <AppIcon name="search" class="size-4" />
              </span>
              <input
                v-model="search"
                type="search"
                class="input h-10 w-full pl-9 text-sm"
                placeholder="Search by group name or slug"
                aria-label="Search groups by name or slug"
                autocomplete="off"
              />
            </label>
            <div class="flex flex-wrap items-center gap-2">
              <div class="join" role="group" aria-label="Filter groups by status">
                <button
                  v-for="option in filterOptions"
                  :key="option.value"
                  type="button"
                  class="btn btn-sm join-item"
                  :class="filter === option.value ? 'btn-primary' : 'btn-outline'"
                  :aria-pressed="filter === option.value"
                  @click="filter = option.value"
                >
                  {{ option.label }}
                </button>
              </div>
              <button
                v-if="hasFilters"
                type="button"
                class="btn btn-text btn-sm h-10 gap-1.5 px-2.5 text-xs font-semibold text-primary"
                @click="clearFilters"
              >
                <AppIcon name="x" class="size-3.5" />Clear
              </button>
            </div>
          </div>
        </section>

        <section
          class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm"
          aria-labelledby="groups-table-title"
        >
          <div
            class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5"
          >
            <div class="min-w-0">
              <h2 id="groups-table-title" class="text-sm font-bold tracking-tight">
                Group catalogue
              </h2>
              <p class="mt-0.5 text-[11px] text-base-content/45">
                Open a group to see every service in it.
              </p>
            </div>
            <p class="text-xs font-medium text-base-content/45" aria-live="polite">
              <template v-if="pending">Loading groups…</template>
              <template v-else>Showing {{ matched.length }} of {{ rows.length }} groups</template>
            </p>
          </div>

          <div v-if="pending && !rows.length" class="flex justify-center py-16">
            <span class="loading loading-spinner" />
          </div>

          <div v-else-if="!matched.length" class="px-6 py-16 text-center">
            <span
              class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
            >
              <AppIcon name="search" class="size-6" />
            </span>
            <h3 class="mt-4 text-base font-bold tracking-tight">No groups match</h3>
            <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
              Try a different name, slug or status filter.
            </p>
            <button
              type="button"
              class="btn btn-outline btn-sm mt-5 gap-1.5 border-base-300 bg-base-100"
              @click="clearFilters"
            >
              <AppIcon name="x" class="size-3.5" />Clear filters
            </button>
          </div>

          <div v-else class="overflow-x-auto">
            <table class="admin-table w-full text-left">
              <thead>
                <tr>
                  <th scope="col" class="min-w-[14rem]">Group</th>
                  <th scope="col" class="hidden min-w-[6rem] sm:table-cell">Services</th>
                  <th scope="col" class="min-w-[12rem]">Status summary</th>
                  <th scope="col" class="hidden min-w-[7rem] md:table-cell">Last checked</th>
                  <th scope="col" class="w-[7rem] text-right">Open</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-base-300/55">
                <tr v-for="row in matched" :key="row.summary.slug">
                  <td>
                    <NuxtLink
                      :to="`/groups/${row.summary.slug}`"
                      class="flex min-w-0 items-center gap-2.5"
                    >
                      <VendorLogo
                        :src="row.summary.logoUrl"
                        :name="row.summary.name"
                        :size="30"
                      />
                      <span class="min-w-0">
                        <span class="block font-semibold leading-snug text-base-content">
                          {{ row.summary.name }}
                        </span>
                        <span
                          class="mt-0.5 block truncate font-mono text-[11px] text-base-content/40"
                        >
                          /groups/{{ row.summary.slug }}
                        </span>
                      </span>
                    </NuxtLink>
                  </td>
                  <td class="hidden whitespace-nowrap text-xs text-base-content/55 sm:table-cell">
                    {{ serviceCount(row) }}
                    {{ serviceCount(row) === 1 ? 'service' : 'services' }}
                  </td>
                  <td>
                    <div
                      v-if="!serviceCount(row)"
                      class="text-xs text-base-content/40"
                    >
                      No services
                    </div>
                    <div v-else class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
                      <span class="inline-flex items-center gap-1.5">
                        <span class="size-1.5 shrink-0 rounded-full bg-success" />
                        {{ counts(row).ok }} operational
                      </span>
                      <span
                        v-if="counts(row).degraded"
                        class="inline-flex items-center gap-1.5"
                      >
                        <span class="size-1.5 shrink-0 rounded-full bg-warning" />
                        {{ counts(row).degraded }} degraded
                      </span>
                      <span v-if="counts(row).outage" class="inline-flex items-center gap-1.5">
                        <span class="size-1.5 shrink-0 rounded-full bg-error" />
                        {{ counts(row).outage }} {{ counts(row).outage === 1 ? 'outage' : 'outages' }}
                      </span>
                      <span v-if="counts(row).other" class="inline-flex items-center gap-1.5">
                        <span class="size-1.5 shrink-0 rounded-full bg-base-content/30" />
                        {{ counts(row).other }} other
                      </span>
                    </div>
                  </td>
                  <td class="hidden whitespace-nowrap text-xs text-base-content/55 md:table-cell">
                    <LiveAgo :at="lastChecked(row)" />
                  </td>
                  <td class="text-right">
                    <NuxtLink
                      :to="`/groups/${row.summary.slug}`"
                      class="inline-flex items-center gap-1 whitespace-nowrap text-xs font-semibold text-primary hover:underline"
                      :aria-label="`View group ${row.summary.name}`"
                      :title="`View group ${row.summary.name}`"
                    >
                      View
                      <AppIcon name="arrow-right" class="size-3.5" />
                    </NuxtLink>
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

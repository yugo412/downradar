<script setup lang="ts">
import type { Vendor } from '~/types/api'

type StatusFilter = 'all' | 'ok' | 'degraded' | 'outage'
type SortOption = 'name' | 'problems' | 'checked'

const { data, error } = await useFetch<{ vendors: Vendor[]; count: number }>('/api/v1/vendors')

const vendors = computed(() => data.value?.vendors ?? [])

const route = useRoute()
const router = useRouter()

function chosenStatus(raw: unknown): StatusFilter {
  const value = String(raw ?? '')
  return value === 'ok' || value === 'degraded' || value === 'outage' ? value : 'all'
}

function chosenSort(raw: unknown): SortOption {
  const value = String(raw ?? '')
  return value === 'problems' || value === 'checked' ? value : 'name'
}

const queryInput = ref(String(route.query.q ?? ''))
const statusFilter = ref<StatusFilter>(chosenStatus(route.query.status))
const groupFilter = ref(String(route.query.group ?? ''))
const sort = ref<SortOption>(chosenSort(route.query.sort))

const statusOptions = computed(() => [
  {
    value: 'all' as const,
    label: 'All',
    count: vendors.value.length,
    dot: 'bg-base-content/35',
  },
  {
    value: 'ok' as const,
    label: 'Operational',
    count: vendors.value.filter((v) => v.status === 'ok').length,
    dot: 'bg-success',
  },
  {
    value: 'degraded' as const,
    label: 'Degraded',
    count: vendors.value.filter((v) => v.status === 'degraded' || v.status === 'partial').length,
    dot: 'bg-warning',
  },
  {
    value: 'outage' as const,
    label: 'Outage',
    count: vendors.value.filter((v) => v.status === 'major').length,
    dot: 'bg-error',
  },
])

const stats = computed(() => {
  let operational = 0
  let degraded = 0
  let outage = 0
  for (const vendor of vendors.value) {
    if (vendor.status === 'ok') operational++
    else if (vendor.status === 'degraded' || vendor.status === 'partial') degraded++
    else if (vendor.status === 'major') outage++
  }
  return { total: vendors.value.length, operational, degraded, outage }
})

const groupOptions = computed(() =>
  [...new Set(vendors.value.map((v) => (v.category ?? '').trim()).filter(Boolean))].sort((a, b) =>
    a.localeCompare(b),
  ),
)

const hasFilters = computed(
  () =>
    Boolean(queryInput.value.trim()) ||
    statusFilter.value !== 'all' ||
    Boolean(groupFilter.value) ||
    sort.value !== 'name',
)

function matchesStatus(vendor: Vendor, filter: StatusFilter) {
  if (filter === 'all') return true
  if (filter === 'ok') return vendor.status === 'ok'
  if (filter === 'degraded') return vendor.status === 'degraded' || vendor.status === 'partial'
  return vendor.status === 'major'
}

function matchesQuery(vendor: Vendor, raw: string) {
  const tokens = raw.trim().toLowerCase().split(/\s+/).filter(Boolean)
  if (!tokens.length) return true
  const haystack = [
    vendor.name,
    vendor.slug,
    vendor.url,
    serviceRegionCode(vendor),
    vendor.region ?? '',
    vendor.category ?? '',
    vendor.groupName ?? '',
    vendor.groupSlug ?? '',
    ...(vendor.aliases ?? []),
  ]
    .join(' ')
    .toLowerCase()
  return tokens.every((token) => haystack.includes(token))
}

const filtered = computed(() =>
  vendors.value.filter(
    (vendor) =>
      matchesStatus(vendor, statusFilter.value) &&
      (!groupFilter.value || vendor.category === groupFilter.value) &&
      matchesQuery(vendor, queryInput.value),
  ),
)

const sorted = computed(() => {
  const rows = [...filtered.value]
  if (sort.value === 'name') {
    return rows.sort((a, b) => a.name.localeCompare(b.name))
  }
  if (sort.value === 'checked') {
    return rows.sort(
      (a, b) => Date.parse(b.lastPolledAt ?? '') - Date.parse(a.lastPolledAt ?? ''),
    )
  }
  return rows.sort(
    (a, b) => severity(b.status) - severity(a.status) || a.name.localeCompare(b.name),
  )
})

const PAGE_SIZE = 24
const shownLimit = ref(PAGE_SIZE)

const visible = computed(() => sorted.value.slice(0, shownLimit.value))
const hasMore = computed(() => sorted.value.length > shownLimit.value)

watch([queryInput, statusFilter, groupFilter, sort], () => {
  shownLimit.value = PAGE_SIZE
})

function loadMore() {
  shownLimit.value += PAGE_SIZE
}

function clearFilters() {
  queryInput.value = ''
  statusFilter.value = 'all'
  groupFilter.value = ''
  sort.value = 'name'
}

function syncUrl() {
  const params: Record<string, string> = {}
  const search = queryInput.value.trim()
  if (search) params.q = search
  if (statusFilter.value !== 'all') params.status = statusFilter.value
  if (groupFilter.value) params.group = groupFilter.value
  if (sort.value !== 'name') params.sort = sort.value

  const current = route.query
  const keys = Object.keys(params)
  const unchanged =
    keys.length === Object.keys(current).length &&
    keys.every((key) => String(current[key] ?? '') === params[key])
  if (!unchanged) router.replace({ query: params })
}

let urlSyncTimer: ReturnType<typeof setTimeout> | undefined
watch(queryInput, () => {
  clearTimeout(urlSyncTimer)
  urlSyncTimer = setTimeout(syncUrl, 250)
})

onBeforeUnmount(() => clearTimeout(urlSyncTimer))
watch([statusFilter, groupFilter, sort], syncUrl)

watch(
  () => route.query,
  (value) => {
    const search = String(value.q ?? '')
    if (search !== queryInput.value.trim()) queryInput.value = search

    const status = chosenStatus(value.status)
    if (status !== statusFilter.value) statusFilter.value = status

    const group = String(value.group ?? '')
    if (group !== groupFilter.value) groupFilter.value = group

    const order = chosenSort(value.sort)
    if (order !== sort.value) sort.value = order
  },
)

type SuggestState = 'idle' | 'sending' | 'sent' | 'exists' | 'error'

const suggestState = ref<SuggestState>('idle')
const suggestUrl = ref('')
const suggestMessage = ref('')
const suggestLink = ref('')

const suggestName = computed({
  get: () => queryInput.value,
  set: (value: string) => {
    queryInput.value = value
  },
})

watch(queryInput, () => {
  if (suggestState.value === 'sending') return
  suggestState.value = 'idle'
  suggestMessage.value = ''
  suggestLink.value = ''
})

async function submitSuggestion() {
  suggestState.value = 'sending'
  suggestMessage.value = ''
  suggestLink.value = ''

  try {
    await $fetch<{ status: string; slug: string }>('/api/v1/suggest', {
      method: 'POST',
      body: { name: suggestName.value, url: suggestUrl.value },
    })
    suggestState.value = 'sent'
  } catch (err: unknown) {
    const payload = (err as { data?: { error?: string; vendorSlug?: string } })?.data

    if (payload?.vendorSlug) {
      suggestState.value = 'exists'
      suggestMessage.value = errorMessage(payload.error, 'That service has already been suggested.')
      suggestLink.value = `/${payload.vendorSlug}`
    } else {
      suggestState.value = 'error'
      suggestMessage.value = errorMessage(
        payload?.error,
        'Could not send the suggestion. Please try again.',
      )
    }
  }
}

function groupLabel(vendor: Vendor) {
  return vendor.groupName || vendor.category || ''
}

function groupTarget(vendor: Vendor) {
  if (vendor.groupSlug) return { path: `/groups/${vendor.groupSlug}` }
  return { path: '/services', query: { group: vendor.category ?? '' } }
}

useSeoMeta({
  title: 'All monitored services',
  description:
    'Every service DownRadar monitors, from official status pages and user-run HTTP monitors. Search by name, slug, group or region code, then open a service for its components and incidents.',
  ogTitle: 'DownRadar: all monitored services',
  ogDescription:
    'Search every service DownRadar monitors by name, group, slug or region code.',
  ogType: 'website',
})
</script>

<template>
  <div class="mx-auto max-w-7xl px-4 pb-16 pt-6 sm:px-6 lg:px-8">
    <!-- Header -->
    <section class="hero-surface card overflow-hidden border border-base-300 shadow-sm">
      <div class="relative grid gap-6 p-5 sm:p-7 lg:grid-cols-[1.3fr_1fr] lg:items-center">
        <div>
          <div class="flex flex-wrap items-center gap-2 text-xs text-base-content/45">
            <span class="badge badge-soft badge-primary badge-sm gap-1">
              <AppIcon name="layers" class="size-3.5" />Service directory
            </span>
            <span>Official status pages + user-run monitors</span>
          </div>
          <h1 class="mt-4 text-[2rem] font-extrabold leading-[1.08] tracking-[-0.035em] sm:text-4xl">
            All monitored services
          </h1>
          <p class="mt-3 max-w-xl text-sm leading-relaxed text-base-content/55 sm:text-base">
            Search every cloud region, SaaS product and developer tool DownRadar watches. Filter by
            status or category, then open a service for its components, incidents and recent history.
          </p>
          <div class="mt-4 flex flex-wrap items-center gap-x-5 gap-y-2 text-xs text-base-content/45">
            <span class="inline-flex items-center gap-1.5">
              <AppIcon name="circle-check" class="size-3.5 text-success" />
              15 min default · 5 min during incidents
            </span>
            <span class="inline-flex items-center gap-1.5">
              <AppIcon name="globe" class="size-3.5 text-primary" />
              {{ groupOptions.length }} categories
            </span>
            <span class="inline-flex items-center gap-1.5">
              <AppIcon name="code" class="size-3.5 text-base-content/45" />
              No crowdsourced guessing
            </span>
          </div>
        </div>

        <div class="grid grid-cols-2 gap-3">
          <div class="rounded-xl border border-base-300/70 bg-base-100/80 p-4 shadow-sm backdrop-blur">
            <p
              class="flex items-center gap-1.5 text-[10px] font-bold uppercase tracking-[0.1em] text-base-content/40"
            >
              <span class="size-1.5 rounded-full bg-base-content/35"></span>In directory
            </p>
            <p class="mt-1 text-2xl font-bold tracking-tight">{{ stats.total }}</p>
            <p class="mt-0.5 text-[11px] text-base-content/45">Filterable services</p>
          </div>
          <div class="rounded-xl border border-base-300/70 bg-base-100/80 p-4 shadow-sm backdrop-blur">
            <p
              class="flex items-center gap-1.5 text-[10px] font-bold uppercase tracking-[0.1em] text-base-content/40"
            >
              <span class="size-1.5 rounded-full bg-success"></span>Operational
            </p>
            <p class="mt-1 text-2xl font-bold tracking-tight text-success">{{ stats.operational }}</p>
            <p class="mt-0.5 text-[11px] text-base-content/45">Fully working</p>
          </div>
          <div class="rounded-xl border border-base-300/70 bg-base-100/80 p-4 shadow-sm backdrop-blur">
            <p
              class="flex items-center gap-1.5 text-[10px] font-bold uppercase tracking-[0.1em] text-base-content/40"
            >
              <span class="size-1.5 rounded-full bg-warning"></span>Degraded
            </p>
            <p class="mt-1 text-2xl font-bold tracking-tight text-warn-strong">
              {{ stats.degraded }}
            </p>
            <p class="mt-0.5 text-[11px] text-base-content/45">Slower or partly affected</p>
          </div>
          <div class="rounded-xl border border-base-300/70 bg-base-100/80 p-4 shadow-sm backdrop-blur">
            <p
              class="flex items-center gap-1.5 text-[10px] font-bold uppercase tracking-[0.1em] text-base-content/40"
            >
              <span class="size-1.5 rounded-full bg-error"></span>Outage
            </p>
            <p class="mt-1 text-2xl font-bold tracking-tight text-error">{{ stats.outage }}</p>
            <p class="mt-0.5 text-[11px] text-base-content/45">Major outage right now</p>
          </div>
        </div>
      </div>
    </section>

    <!-- Toolbar -->
    <section
      class="mt-6 rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm"
      aria-label="Filter all services"
    >
      <div class="flex flex-col gap-3 sm:flex-row sm:items-center">
        <div class="relative min-w-0 flex-1">
          <AppIcon
            name="search"
            class="pointer-events-none absolute left-3 top-1/2 z-10 size-4 -translate-y-1/2 text-base-content/35"
          />
          <input
            v-model="queryInput"
            type="search"
            class="input h-10 w-full pl-9 pr-10 text-sm"
            placeholder="Search services or regions"
            aria-label="Search all services"
            autocomplete="off"
            spellcheck="false"
          />
          <button
            v-if="queryInput"
            type="button"
            class="btn btn-text btn-xs btn-circle absolute right-1.5 top-1/2 z-10 h-7 w-7 -translate-y-1/2 text-base-content/40"
            aria-label="Clear search"
            @click="queryInput = ''"
          >
            <AppIcon name="x" class="size-3.5" />
          </button>
        </div>
        <button
          v-if="hasFilters"
          type="button"
          class="btn btn-text btn-sm h-9 shrink-0 gap-1.5 self-start px-3 font-semibold text-primary sm:self-auto"
          @click="clearFilters"
        >
          <AppIcon name="x" class="size-3.5" />Clear filters
        </button>
      </div>

      <div
        class="mt-4 flex flex-col gap-3 border-t border-base-300/60 pt-3.5 xl:flex-row xl:items-center xl:justify-between"
      >
        <div
          class="grid grid-cols-2 gap-2 sm:flex sm:flex-wrap"
          role="group"
          aria-label="Filter by status"
        >
          <button
            v-for="option in statusOptions"
            :key="option.value"
            type="button"
            class="btn btn-sm"
            :class="statusFilter === option.value ? 'btn-primary' : 'btn-outline'"
            :aria-pressed="statusFilter === option.value"
            @click="statusFilter = option.value"
          >
            <span class="mr-1 inline-block size-1.5 rounded-full" :class="option.dot"></span>
            {{ option.label }}
            <span class="ml-0.5 text-[10px] opacity-70">{{ option.count }}</span>
          </button>
        </div>

        <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
          <label
            class="flex flex-col gap-1 text-xs text-base-content/45 sm:flex-row sm:items-center sm:gap-1.5"
          >
            <span class="shrink-0">Category</span>
            <select v-model="groupFilter" class="select select-sm w-full sm:w-44">
              <option value="">All categories</option>
              <option v-for="group in groupOptions" :key="group" :value="group">{{ group }}</option>
            </select>
          </label>
          <label
            class="flex flex-col gap-1 text-xs text-base-content/45 sm:flex-row sm:items-center sm:gap-1.5"
          >
            <span class="shrink-0">Sort</span>
            <select v-model="sort" class="select select-sm w-full sm:w-40">
              <option value="name">Name A-Z</option>
              <option value="problems">Problems first</option>
              <option value="checked">Recently checked</option>
            </select>
          </label>
        </div>
      </div>
    </section>

    <AlertBox v-if="error" tone="error" title="Could not load the service directory" class="mt-4">
      The API may still be warming up.
    </AlertBox>

    <div
      v-else-if="!vendors.length"
      class="mt-4 flex items-center justify-center gap-3 rounded-2xl border border-base-300 bg-base-100 py-16 opacity-70"
    >
      <span class="loading loading-spinner" />
      <span>Loading services…</span>
    </div>

    <!-- Directory list -->
    <section
      v-else
      class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm"
      aria-labelledby="services-list-title"
    >
      <h2 id="services-list-title" class="sr-only">Services</h2>
      <div class="services-head" aria-hidden="true">
        <span>Service</span>
        <span>Group / provider</span>
        <span>Status</span>
        <span>Components</span>
        <span>Last checked</span>
      </div>

      <div v-if="visible.length" class="divide-y divide-base-300/55">
        <div v-for="vendor in visible" :key="vendor.slug" class="service-row relative">
          <div class="sr-svc flex min-w-0 items-start gap-3">
            <VendorLogo :src="vendor.logoUrl" :name="vendor.name" :size="32" />
            <div class="min-w-0 flex-1">
              <!-- The title link stretches over the whole row, so tapping
                   anywhere opens the service; the group link sits above it. -->
              <NuxtLink
                :to="`/${vendor.slug}`"
                class="block truncate text-sm font-semibold text-base-content transition-colors after:absolute after:inset-0 after:content-[''] hover:text-primary"
                :title="`Open ${serviceFullName(vendor)} status`"
              >
                {{ serviceDisplayName(vendor) }}
              </NuxtLink>
              <div class="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-base-content/40">
                <span class="font-mono">{{ vendor.slug }}</span>
                <span v-if="serviceRegionCode(vendor)" class="suggestion-code">
                  {{ serviceRegionCode(vendor) }}
                </span>
              </div>
              <p class="mt-1 text-[11px] text-base-content/40 lg:hidden">
                {{ vendor.components }} components · checked
                <LiveAgo :at="vendor.lastPolledAt" />
              </p>
            </div>
          </div>

          <div class="sr-group min-w-0">
            <NuxtLink
              v-if="groupLabel(vendor)"
              :to="groupTarget(vendor)"
              class="relative z-10 inline-flex max-w-full items-center gap-1 text-xs font-medium text-base-content/55 transition-colors hover:text-primary"
              :title="`Open ${groupLabel(vendor)}`"
            >
              <AppIcon name="layers" class="size-3.5 shrink-0 text-base-content/35" />
              <span class="truncate">{{ groupLabel(vendor) }}</span>
            </NuxtLink>
          </div>

          <div class="sr-status">
            <StatusBadge :status="vendor.status" size="xs" />
            <p
              v-if="statusScopeLabel(vendor)"
              class="mt-1 text-[10px] leading-snug text-base-content/45"
            >
              {{ statusScopeLabel(vendor) }}
              <template v-if="vendor.statusSource === 'vendor'"> · vendor-reported</template>
            </p>
          </div>

          <div class="sr-comp text-xs text-base-content/45">
            <span class="font-semibold text-base-content/70">{{ vendor.components }}</span>
            components
          </div>

          <div class="sr-checked text-[11px] text-base-content/40">
            Checked <LiveAgo :at="vendor.lastPolledAt" />
          </div>
        </div>
      </div>

      <div v-else class="empty-state m-4 rounded-xl px-6 py-12 text-center sm:m-5">
        <span
          class="mx-auto grid size-11 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
        >
          <AppIcon name="search" class="size-5" />
        </span>
        <h3 class="mt-3 text-base font-semibold">No services match these filters</h3>
        <p class="mt-1 text-sm text-base-content/50">
          Try a service name, a slug like “aws-us-east-1”, a region code like “us-west-2”, or clear
          the filters.
        </p>
        <button type="button" class="btn btn-outline btn-sm mt-4 border-base-300 bg-base-100" @click="clearFilters">
          Clear filters
        </button>

        <div
          v-if="queryInput.trim() && statusFilter === 'all' && !groupFilter"
          class="mx-auto mt-8 max-w-xl border-t border-base-300/60 pt-6 text-left"
        >
          <h4 class="text-sm font-semibold">Suggest “{{ queryInput.trim() }}”</h4>
          <p class="mt-1 text-xs text-base-content/50">
            We do not monitor that service yet. Send it to the review queue and a moderator will take
            a look.
          </p>

          <AlertBox
            v-if="suggestState === 'sent'"
            tone="success"
            role="status"
            title="Suggestion received"
            class="mt-3"
          >
            A moderator will review it before it starts being monitored.
          </AlertBox>

          <AlertBox
            v-else-if="suggestState === 'exists'"
            tone="warning"
            role="status"
            title="This service is already listed"
            class="mt-3"
          >
            <p>{{ suggestMessage }}</p>
            <NuxtLink :to="suggestLink" class="link text-sm">Open its status page</NuxtLink>
          </AlertBox>

          <form v-else class="mt-3 flex flex-col gap-3" @submit.prevent="submitSuggestion">
            <div class="grid gap-3 sm:grid-cols-2">
              <label class="block text-xs font-semibold text-base-content/65">
                Service name
                <input
                  v-model="suggestName"
                  type="text"
                  class="input mt-1.5 h-10 w-full text-sm"
                  placeholder="e.g. Some Service"
                  maxlength="80"
                  required
                />
              </label>
              <label class="block text-xs font-semibold text-base-content/65">
                Status page URL (optional)
                <input
                  v-model="suggestUrl"
                  type="url"
                  class="input mt-1.5 h-10 w-full text-sm"
                  placeholder="https://status.example.com"
                  maxlength="300"
                />
              </label>
            </div>

            <div class="flex flex-wrap items-center gap-3">
              <button
                type="submit"
                class="btn btn-primary btn-sm"
                :disabled="suggestState === 'sending'"
              >
                <span v-if="suggestState === 'sending'" class="loading loading-spinner loading-xs" />
                {{ suggestState === 'sending' ? 'Sending…' : 'Suggest this service' }}
              </button>
              <span class="text-xs opacity-60">
                Goes to a review queue, nothing is monitored until it is approved.
              </span>
            </div>

            <p v-if="suggestState === 'error'" class="text-sm text-error">{{ suggestMessage }}</p>
          </form>
        </div>
      </div>

      <div
        v-if="visible.length"
        class="flex flex-col items-center justify-between gap-3 border-t border-base-300/60 px-4 py-4 sm:flex-row sm:px-5"
      >
        <p class="text-xs text-base-content/45">
          Showing {{ visible.length }} of {{ sorted.length }} services
        </p>
        <button
          v-if="hasMore"
          type="button"
          class="btn btn-outline btn-sm h-9 gap-1.5 border-base-300 bg-base-100"
          @click="loadMore"
        >
          Load more services
          <AppIcon name="chevron-down" class="size-3.5" />
        </button>
      </div>
    </section>

    <p class="mt-4 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] leading-relaxed text-base-content/40">
      <AppIcon name="info" class="size-3.5 shrink-0" />
      <span>
        The directory lists public services only. Service rows open their status page; a group link
        opens the group page, or filters this directory when the group is a category.
      </span>
    </p>
  </div>
</template>

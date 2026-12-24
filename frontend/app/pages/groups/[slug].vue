<script setup lang="ts">
import type {
  AdminService,
  GroupDetail,
  GroupPayload,
  GroupSummary,
} from '~/types/api'

const route = useRoute()
const slug = computed(() => String(route.params.slug ?? ''))

const { data, error, refresh } = await useFetch<{ group: GroupDetail }>(
  () => `/api/v1/groups/${slug.value}`,
)

if (error.value?.statusCode === 404) {
  throw createError({ statusCode: 404, statusMessage: 'Group not found', fatal: true })
}

const { canManageServices } = useAuth()
const requestFetch = useRequestFetch()

const group = computed(() => data.value?.group)
const services = computed(() => group.value?.services ?? [])
const total = computed(() => services.value.length || group.value?.serviceCount || 0)

// The header shows the address the way a person says it: the protocol is what
// the link carries, not what the label has to repeat.
function displayURL(value: string): string {
  return value.replace(/^https?:\/\//i, '').replace(/\/+$/, '')
}

const groupCategory = computed(() => {
  const categories = [
    ...new Set(services.value.map((service) => (service.category ?? '').trim()).filter(Boolean)),
  ]
  return categories.length === 1 ? categories[0]! : 'Service group'
})

const groupDescription = computed(() => {
  const name = group.value?.name ?? 'this group'
  const source = group.value?.url ? 'the official status page' : 'their official status pages'
  return `The services DownRadar monitors for ${name}, grouped from ${source}. Each service is polled on its own schedule (15 minutes by default) and links to its component-level detail page.`
})

const okServices = computed(() => services.value.filter((service) => service.status === 'ok'))
const issueServices = computed(() => services.value.filter((service) => service.status !== 'ok'))

const okPercent = computed(() => {
  if (!total.value) return '0'
  return ((okServices.value.length / total.value) * 100).toFixed(1).replace(/\.0$/, '')
})

const ISSUE_PLURALS: Record<string, string> = {
  maintenance: 'maintenance',
  degraded: 'degraded',
  partial: 'partial outages',
  major: 'major outages',
  unknown: 'unknown',
}

const issueBreakdown = computed(() => {
  if (!issueServices.value.length) return 'No active issues'
  const counts = new Map<string, number>()
  for (const service of issueServices.value) {
    counts.set(service.status, (counts.get(service.status) ?? 0) + 1)
  }
  return [...counts]
    .map(([status, count]) => {
      const label = ISSUE_PLURALS[status] ?? statusMeta(status).label.toLowerCase()
      return `${count} ${label}`
    })
    .join(' · ')
})

const regionSummary = computed(() => {
  let regions = 0
  let others = 0
  for (const service of services.value) {
    const code = serviceRegionCode(service)
    if (code && code !== 'non-regional') regions++
    else others++
  }
  if (!regions && !others) return 'No services yet'
  const regionPart = regions
    ? `${regions} ${regions === 1 ? 'region' : 'regions'}`
    : ''
  const otherPart = others
    ? `${others} ${others === 1 ? 'entry' : 'entries'} without a region code`
    : ''
  return [regionPart, otherPart].filter(Boolean).join(' · ')
})

const lastCheckedAt = computed(() => {
  let latest = ''
  let latestTime = 0
  for (const service of services.value) {
    if (!service.lastPolledAt) continue
    const time = Date.parse(service.lastPolledAt)
    if (!Number.isNaN(time) && time > latestTime) {
      latestTime = time
      latest = service.lastPolledAt
    }
  }
  return latest
})

useSeoMeta({
  title: () => `${group.value?.name ?? 'Group'} status`,
  description: () =>
    `The services in ${group.value?.name ?? 'this group'} and their current status.`,
})

type GroupFilter = 'all' | 'issue' | 'ok'
type GroupSort = 'status' | 'name'

const filterOptions: { value: GroupFilter; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'issue', label: 'Issues' },
  { value: 'ok', label: 'Operational' },
]

const search = ref('')
const filter = ref<GroupFilter>('all')
const sort = ref<GroupSort>('status')

const sortLabel = computed(() => (sort.value === 'status' ? 'Issues first' : 'Name A–Z'))

function toggleSort() {
  sort.value = sort.value === 'status' ? 'name' : 'status'
}

const hasFilters = computed(() => Boolean(search.value.trim()) || filter.value !== 'all')

function clearFilters() {
  search.value = ''
  filter.value = 'all'
}

function serviceCode(service: { name: string; url?: string | null }): string {
  return serviceRegionCode(service)
}

function serviceTitle(service: { name: string }): string {
  return nameWithoutRegion(service.name) || service.name
}

function componentLine(service: {
  components: number
  degradedComponents: number
}): string {
  const base = `${service.components} ${service.components === 1 ? 'component' : 'components'}`
  if (service.degradedComponents > 0) {
    return `${base} · ${service.degradedComponents} degraded`
  }
  return base
}

const originalOrder = computed(() => {
  const order = new Map<string, number>()
  services.value.forEach((service, index) => order.set(service.slug, index))
  return order
})

// Search tokens match the name, region code, category or aliases, so a query
// like "us-east-1" or "bangkok" narrows the grid without a request.
const matched = computed(() => {
  const tokens = search.value
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)

  let rows = services.value
  if (tokens.length) {
    rows = rows.filter((service) => {
      const haystack = [
        service.name,
        service.slug,
        service.category ?? '',
        serviceRegionCode(service),
        ...(service.aliases ?? []),
      ]
        .join(' ')
        .toLowerCase()
      return tokens.every((token) => haystack.includes(token))
    })
  }

  if (filter.value === 'issue') rows = rows.filter((service) => service.status !== 'ok')
  else if (filter.value === 'ok') rows = rows.filter((service) => service.status === 'ok')

  const ordered = [...rows]
  if (sort.value === 'name') {
    ordered.sort((a, b) => a.name.localeCompare(b.name))
  } else {
    ordered.sort((a, b) => {
      const left = a.status === 'ok' ? 1 : 0
      const right = b.status === 'ok' ? 1 : 0
      return (
        left - right ||
        (originalOrder.value.get(a.slug) ?? 0) - (originalOrder.value.get(b.slug) ?? 0)
      )
    })
  }
  return ordered
})

const refreshing = ref(false)

async function refreshGroup() {
  refreshing.value = true
  try {
    await refresh()
  } finally {
    refreshing.value = false
  }
}

// The other groups are links at the bottom of the page. Each summary is read
// with its services so the card can show how many are operational without a
// separate status field on the list answer.
const { data: relatedGroups } = await useAsyncData(
  () => `group-related:${slug.value}`,
  async () => {
    try {
      const list = await requestFetch<{ groups: GroupSummary[] }>('/api/v1/groups')
      const others = (list.groups ?? []).filter((item) => item.slug !== slug.value).slice(0, 3)
      return Promise.all(
        others.map(async (summary) => {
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
    } catch {
      return []
    }
  },
)

type RelatedGroup = {
  summary: GroupSummary
  detail: GroupDetail | null
}

function relatedMeta(item: RelatedGroup): string {
  const detail = item.detail
  const count = detail?.services.length ?? item.summary.serviceCount
  const noun = count === 1 ? 'service' : 'services'
  if (!detail) return `${count} ${noun}`
  const issues = detail.services.filter((service) => service.status !== 'ok').length
  if (!issues) return `${count} ${noun} · no active issues`
  return `${count} ${noun} · ${issues} ${issues === 1 ? 'service' : 'services'} with issues`
}

function relatedStatus(item: RelatedGroup): string {
  const detail = item.detail
  if (!detail) return 'unknown'
  let worst = 'ok'
  for (const service of detail.services) {
    if (severity(service.status) > severity(worst)) worst = service.status
  }
  return worst
}

const editing = ref(false)
const busy = ref(false)
const formError = ref('')

const addBusy = ref(false)
const addError = ref('')

const removing = ref(false)
const removeBusy = ref(false)
const removeError = ref('')

async function save(payload: GroupPayload) {
  busy.value = true
  formError.value = ''

  try {
    await $fetch(`/api/v1/staff/groups/${slug.value}`, {
      method: 'PATCH',
      body: payload,
    })
    editing.value = false
    await refresh()
  } catch (err) {
    formError.value = apiError(err)
  } finally {
    busy.value = false
  }
}

// The edit panel is also where a group is filled: the picker searches the
// catalogue, and the service moves into this group through its own edit route.
async function addService(service: AdminService) {
  const current = group.value
  if (!current) return

  addBusy.value = true
  addError.value = ''

  try {
    await $fetch(`/api/v1/services/${service.slug}`, {
      method: 'PATCH',
      body: { groupId: current.id },
    })
    await refresh()
  } catch (err) {
    addError.value = apiError(err, 'Could not add the service.')
  } finally {
    addBusy.value = false
  }
}

async function remove() {
  removeBusy.value = true
  removeError.value = ''

  try {
    await $fetch(`/api/v1/staff/groups/${slug.value}`, { method: 'DELETE' })
    await navigateTo('/groups')
  } catch (err) {
    removeError.value = apiError(err, 'Could not delete the group.')
  } finally {
    removeBusy.value = false
  }
}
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
            <li>
              <NuxtLink to="/services" class="transition-colors hover:text-primary">
                Services
              </NuxtLink>
            </li>
            <li class="text-base-content/20">
              <AppIcon name="chevron-right" class="size-3.5" />
            </li>
            <li aria-current="page" class="font-medium text-base-content/70">
              {{ group?.name ?? 'Group' }}
            </li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-6 pb-16 sm:px-6 lg:px-8">
      <div v-if="error" role="alert" class="alert alert-error">
        <span>This group could not be loaded right now. The API may be restarting.</span>
      </div>

      <template v-else-if="group">
        <!-- Group header and summary -->
        <section class="card overflow-hidden border border-base-300 bg-base-100 shadow-sm">
          <div class="hero-surface border-b border-base-300/70 p-5 sm:p-7">
            <div
              class="relative flex flex-col gap-5 lg:flex-row lg:items-start lg:justify-between"
            >
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-2 text-xs text-base-content/45">
                  <span class="capitalize">{{ groupCategory }}</span>
                  <template v-if="group.url">
                    <span class="size-1 rounded-full bg-base-content/20" />
                    <a
                      :href="group.url"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="inline-flex items-center gap-1 font-medium text-base-content/60 hover:text-primary"
                    >
                      {{ displayURL(group.url) }}
                      <AppIcon name="external" class="size-3" />
                    </a>
                  </template>
                </div>
                <div class="mt-4 flex items-start gap-4">
                  <VendorLogo :src="group.logoUrl" :name="group.name" :size="56" />
                  <div class="min-w-0">
                    <h1
                      class="text-[1.85rem] leading-[1.1] font-bold tracking-[-0.03em] sm:text-4xl"
                    >
                      {{ group.name }}
                    </h1>
                    <p class="mt-2 max-w-2xl text-sm leading-relaxed text-base-content/55">
                      {{ groupDescription }}
                    </p>
                  </div>
                </div>
              </div>
              <div class="flex shrink-0 flex-wrap items-center gap-2.5 lg:pt-7">
                <button
                  type="button"
                  class="btn btn-outline btn-sm h-10 gap-1.5 border-base-300 bg-base-100 px-4"
                  :disabled="refreshing"
                  @click="refreshGroup"
                >
                  <AppIcon name="refresh" class="size-4" :class="{ 'animate-spin': refreshing }" />
                  Refresh
                </button>
                <ClientOnly>
                  <GroupMenu
                    v-if="canManageServices"
                    :name="group.name"
                    @edit="editing = true"
                    @remove="removing = true"
                  />
                </ClientOnly>
              </div>
            </div>
          </div>
          <div class="grid gap-4 p-5 sm:grid-cols-2 sm:p-6 lg:grid-cols-4">
            <div class="rounded-xl border border-base-300/70 bg-base-200/35 p-4">
              <p class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Services in group
              </p>
              <p class="mt-1 text-2xl font-bold tracking-tight">{{ total }}</p>
              <p class="mt-0.5 text-xs text-base-content/45">{{ regionSummary }}</p>
            </div>
            <div class="rounded-xl border border-base-300/70 bg-base-200/35 p-4">
              <p class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Fully operational
              </p>
              <p class="mt-1 text-2xl font-bold tracking-tight text-success">
                {{ okServices.length }}
              </p>
              <p class="mt-0.5 text-xs text-base-content/45">
                {{ okPercent }}% of the group
              </p>
            </div>
            <div class="rounded-xl border border-base-300/70 bg-base-200/35 p-4">
              <p class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Having issues
              </p>
              <p class="mt-1 text-2xl font-bold tracking-tight text-warn-strong">
                {{ issueServices.length }}
              </p>
              <p class="mt-0.5 text-xs text-base-content/45">{{ issueBreakdown }}</p>
            </div>
            <div class="rounded-xl border border-base-300/70 bg-base-200/35 p-4">
              <p class="text-[10px] font-bold tracking-[0.1em] text-base-content/40 uppercase">
                Last checked
              </p>
              <p class="mt-1 text-2xl font-bold tracking-tight">
                <LiveAgo :at="lastCheckedAt" />
              </p>
              <p class="mt-0.5 text-xs text-base-content/45">
                15 min default · 5 min during incidents
              </p>
            </div>
          </div>
        </section>

        <div
          v-if="editing"
          class="mt-6 rounded-xl border border-base-300 bg-base-100 p-5 shadow-sm"
        >
          <GroupForm
            :initial="group"
            submit-label="Save changes"
            :busy="busy"
            :error="formError"
            @submit="save"
            @cancel="editing = false"
          />

          <div class="mt-6 border-t border-base-300 pt-5">
            <ServicePicker :group-id="group.id" @select="addService" />
            <p v-if="addBusy" class="mt-2 text-sm text-base-content/55">Adding the service…</p>
            <p v-else-if="addError" role="alert" class="mt-2 text-sm text-error">
              {{ addError }}
            </p>
            <p v-else class="mt-2 text-xs text-base-content/45">
              Pick a service from the list to put it in this group. A service already in another
              group moves here.
            </p>
          </div>
        </div>

        <!-- Services list -->
        <section class="mt-8" aria-labelledby="group-services-title">
          <div class="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
            <div>
              <h2
                id="group-services-title"
                class="text-xl font-bold tracking-[-0.02em] sm:text-2xl"
              >
                All services in this group
              </h2>
              <p class="mt-1 text-sm text-base-content/50">
                Pick a service to open its detail page. Region codes follow the provider naming
                convention.
              </p>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <div class="join" role="group" aria-label="Filter by status">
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
                type="button"
                class="btn btn-outline btn-sm gap-1.5 border-base-300 bg-base-100"
                :aria-label="`Sort services: ${sortLabel}`"
                @click="toggleSort"
              >
                <AppIcon name="sliders" class="size-3.5" />
                <span>{{ sortLabel }}</span>
              </button>
            </div>
          </div>

          <div
            class="mt-4 flex flex-col gap-3 rounded-2xl border border-base-300 bg-base-100 p-3 shadow-sm sm:flex-row sm:items-center"
          >
            <div class="relative w-full sm:max-w-sm">
              <span
                class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-base-content/35"
              >
                <AppIcon name="search" class="size-4" />
              </span>
              <input
                v-model="search"
                type="search"
                class="input h-10 w-full pl-9 text-sm"
                placeholder="Search service or code — try “us-east-1”"
                aria-label="Search services in this group"
                autocomplete="off"
              />
            </div>
            <p
              class="text-xs font-medium text-base-content/45 sm:ml-auto"
              aria-live="polite"
            >
              Showing {{ matched.length }} of {{ services.length }} services
            </p>
            <button
              v-if="hasFilters"
              type="button"
              class="btn btn-text btn-xs h-8 shrink-0 gap-1 px-2 text-xs font-semibold text-primary"
              @click="clearFilters"
            >
              Clear filters
            </button>
          </div>

          <div
            v-if="!services.length"
            class="empty-state mt-4 rounded-2xl px-6 py-12 text-center"
          >
            <h3 class="text-base font-semibold">No services in this group yet</h3>
            <ClientOnly>
              <p v-if="canManageServices" class="mt-1 text-sm text-base-content/50">
                Open a service, edit it, and pick this group in the group field.
              </p>
            </ClientOnly>
          </div>

          <div
            v-else-if="!matched.length"
            class="empty-state mt-4 rounded-2xl px-6 py-12 text-center"
          >
            <span
              class="mx-auto grid size-11 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
            >
              <AppIcon name="search" class="size-5" />
            </span>
            <h3 class="mt-3 text-base font-semibold">No service matches your filters</h3>
            <p class="mt-1 text-sm text-base-content/50">
              Try a service name, a code like “us-east-1”, or clear the filters.
            </p>
            <button
              type="button"
              class="btn btn-outline btn-sm mt-4 border-base-300 bg-base-100"
              @click="clearFilters"
            >
              Clear filters
            </button>
          </div>

          <div v-else class="mt-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <NuxtLink
              v-for="service in matched"
              :key="service.slug"
              :to="`/${service.slug}`"
              class="group-service-card card border border-base-300 bg-base-100 shadow-sm"
            >
              <div class="card-body gap-0 p-4">
                <div class="flex items-start justify-between gap-3">
                  <div class="flex min-w-0 items-center gap-2.5">
                    <VendorLogo :src="service.logoUrl" :name="service.name" :size="32" />
                    <div class="min-w-0">
                      <h3 class="truncate text-sm font-semibold">{{ serviceTitle(service) }}</h3>
                    </div>
                  </div>
                  <StatusBadge :status="service.status" size="sm" />
                </div>
                <div class="mt-3 flex items-center justify-between gap-2">
                  <code v-if="serviceCode(service)" class="region-code">
                    {{ serviceCode(service) }}
                  </code>
                  <span v-else class="text-[11px] text-base-content/40">
                    {{ service.category || 'Service' }}
                  </span>
                  <span class="text-[11px] text-base-content/40">
                    {{ componentLine(service) }}
                  </span>
                </div>
                <div
                  class="mt-2.5 flex items-center justify-between text-[11px] text-base-content/40"
                >
                  <span>Last checked <LiveAgo :at="service.lastPolledAt" /></span>
                  <span class="inline-flex items-center gap-1 whitespace-nowrap font-semibold text-primary">
                    View status <AppIcon name="arrow-right" class="size-3" />
                  </span>
                </div>
              </div>
            </NuxtLink>
          </div>
        </section>

        <!-- Related groups -->
        <section
          v-if="relatedGroups?.length"
          class="mt-10"
          aria-labelledby="related-groups-title"
        >
          <div class="flex items-end justify-between gap-3">
            <div>
              <h2 id="related-groups-title" class="text-lg font-bold tracking-tight">
                Other cloud provider groups
              </h2>
              <p class="mt-1 text-sm text-base-content/50">Same layout, one group per provider.</p>
            </div>
            <NuxtLink
              to="/services"
              class="inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
            >
              All services <AppIcon name="arrow-right" class="size-3.5" />
            </NuxtLink>
          </div>
          <div class="mt-4 grid gap-4 sm:grid-cols-3">
            <NuxtLink
              v-for="item in relatedGroups"
              :key="item.summary.slug"
              :to="`/groups/${item.summary.slug}`"
              class="card border border-base-300 bg-base-100 shadow-sm transition-colors hover:border-primary/40"
            >
              <div class="card-body flex-row items-center gap-3 p-4">
                <VendorLogo :src="item.summary.logoUrl" :name="item.summary.name" :size="32" />
                <div class="min-w-0 flex-1">
                  <h3 class="truncate text-sm font-semibold">{{ item.summary.name }}</h3>
                  <p class="mt-0.5 text-xs text-base-content/40">{{ relatedMeta(item) }}</p>
                </div>
                <StatusBadge
                  v-if="item.detail && item.detail.services.length"
                  :status="relatedStatus(item)"
                  size="xs"
                />
              </div>
            </NuxtLink>
          </div>
        </section>
      </template>

      <div v-else class="flex items-center justify-center gap-3 py-16 opacity-70">
        <span class="loading loading-spinner" />
        <span>Loading…</span>
      </div>
    </div>

    <ConfirmDialog
      v-if="removing && group"
      heading="Delete group"
      :message="`${group.name} is deleted for good. Its services stay on the site and simply leave the group.`"
      confirm-label="Delete"
      :busy="removeBusy"
      :error="removeError"
      @cancel="removing = false"
      @confirm="remove"
    />
  </div>
</template>

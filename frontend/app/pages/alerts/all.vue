<script setup lang="ts">
import type { StaffAlert } from '~/types/api'

definePageMeta({ middleware: 'staff', ssr: false })

useSeoMeta({ title: 'All alerts', robots: 'noindex, nofollow' })

const alerts = ref<StaffAlert[]>([])
const loading = ref(true)
const error = ref('')

onMounted(async () => {
  try {
    const res = await $fetch<{ alerts: StaffAlert[]; count: number }>('/api/v1/staff/alerts')
    alerts.value = res.alerts
  } catch (err) {
    error.value = apiError(err, 'Could not load the alerts.')
  } finally {
    loading.value = false
  }

  await nextTick()
  showLinkedAlert()
})

const STATE: Record<StaffAlert['state'], { label: string; cls: string }> = {
  active: { label: 'Subscribed', cls: 'badge-success' },
  paused: { label: 'Paused', cls: 'badge-warning' },
  unsubscribed: { label: 'Unsubscribed', cls: 'badge-secondary' },
}

function stateOf(alert: StaffAlert) {
  return STATE[alert.state] ?? STATE.unsubscribed
}

// What a row watches, which is not always the vendor as a whole: an alert can
// watch the vendor's own status, some of its components, or both.
function serviceLink(alert: StaffAlert) {
  return alert.vendorVisibility === 'private'
    ? `/manage/services/${alert.vendorSlug}`
    : `/${alert.vendorSlug}`
}

function watches(alert: StaffAlert) {
  const parts = alert.wholeService ? ['The whole service'] : []
  parts.push(...(alert.components ?? []))
  const target = parts.join(' · ') || 'The whole service'
  const summary = alertEventSummary(alert.eventKinds)
  return summary ? `${target} · ${summary}` : target
}

// What a row arrives by. The destination is not part of this list: this is a
// support view, not a place to read somebody's address or webhook URL.
const CHANNEL_LABELS: Record<string, string> = {
  email: 'Email',
  push: 'Web Push',
  webhook: 'Webhook',
  telegram: 'Telegram',
  slack: 'Slack',
  discord: 'Discord',
  teams: 'Teams',
  lark: 'Lark',
  ntfy: 'ntfy',
}

function channelNames(alert: StaffAlert) {
  return (alert.channels ?? []).map((kind) => CHANNEL_LABELS[kind] ?? kind)
}

function arrives(alert: StaffAlert) {
  return channelNames(alert).join(' · ')
}

const route = useRoute()
const router = useRouter()

// The filters and the sort live in the query string, so a view can be shared,
// bookmarked, or come back with the back button.
type RowState = 'all' | StaffAlert['state']

const rowStates: { value: RowState; label: string }[] = [
  { value: 'all', label: 'All states' },
  { value: 'active', label: STATE.active.label },
  { value: 'paused', label: STATE.paused.label },
  { value: 'unsubscribed', label: STATE.unsubscribed.label },
]

const requestedState = String(route.query.state ?? 'all') as RowState
const stateFilter = ref<RowState>(
  rowStates.some((state) => state.value === requestedState) ? requestedState : 'all',
)

const requestedChannel = String(route.query.channel ?? '')
const channelFilter = ref(requestedChannel in CHANNEL_LABELS ? requestedChannel : '')

// The input keeps its own value and the URL follows a beat later, so typing does
// not write an address per keystroke.
const searchInput = ref(String(route.query.q ?? ''))
const search = ref(searchInput.value.trim())

const filtered = computed(() => {
  const needle = search.value.trim().toLowerCase()
  return alerts.value.filter((alert) => {
    if (channelFilter.value && !(alert.channels ?? []).includes(channelFilter.value)) return false
    if (stateFilter.value !== 'all' && alert.state !== stateFilter.value) return false
    if (!needle) return true
    return (
      alert.subscriberName.toLowerCase().includes(needle) ||
      alert.subscriberEmail.toLowerCase().includes(needle) ||
      alert.vendorName.toLowerCase().includes(needle) ||
      (alert.vendorRegion ?? '').toLowerCase().includes(needle)
    )
  })
})

const channelOptions = Object.entries(CHANNEL_LABELS).map(([value, label]) => ({ value, label }))

// Sorting happens here rather than in the query, because every row is already in
// the page and a click should not wait for a round trip. A header sorts by itself
// first, and clicking the same one again turns it around. Until a header is
// clicked the list keeps the order the API sent, which is the newest first.
type SortKey = 'subscriber' | 'service' | 'arrives' | 'added' | 'state'

const sortColumns: { key: SortKey; label: string }[] = [
  { key: 'subscriber', label: 'Subscriber' },
  { key: 'service', label: 'Service' },
  { key: 'arrives', label: 'Arrives by' },
  { key: 'added', label: 'Added' },
  { key: 'state', label: 'State' },
]

// ?sort=subscriber&dir=desc. A key nobody knows counts as no key at all, so a
// hand-edited URL lands on the default order rather than an empty list.
function requestedSort(): SortKey | '' {
  const key = String(route.query.sort ?? '')
  return sortColumns.some((column) => column.key === key) ? (key as SortKey) : ''
}

const sortKey = ref<SortKey | ''>(requestedSort())
const sortAsc = ref(route.query.dir !== 'desc')

function sortBy(key: SortKey) {
  if (sortKey.value === key) {
    sortAsc.value = !sortAsc.value
    return
  }
  sortKey.value = key
  sortAsc.value = true
}

function sortField(alert: StaffAlert, key: SortKey): string | number {
  switch (key) {
    case 'subscriber':
      return `${alert.subscriberName} ${alert.subscriberEmail}`
    case 'service':
      return `${alert.vendorName} ${alert.vendorRegion ?? ''}`
    case 'arrives':
      return arrives(alert)
    case 'added':
      return Date.parse(alert.createdAt)
    // The state words sort into the order the filter names them, which is what
    // arriving, held back and ended are.
    case 'state':
      return alert.state
  }
}

const sorted = computed(() => {
  const key = sortKey.value
  if (!key) return filtered.value

  const direction = sortAsc.value ? 1 : -1
  return [...filtered.value].sort((a, b) => {
    const left = sortField(a, key)
    const right = sortField(b, key)
    if (typeof left === 'number' && typeof right === 'number') {
      return (left - right) * direction
    }
    return String(left).localeCompare(String(right)) * direction
  })
})

// Paging is here too, beside the sorting, so turning a page does not go back to
// the API. It is in the address as well, so a page can be linked to.
const PAGE_SIZE = 25

// ?page=2. A page nobody could be on, such as a word or a negative number, is
// read as the first one, the way an unknown sort key is read as no key.
function requestedPage(): number {
  const raw = Number(route.query.page)
  return Number.isFinite(raw) && raw >= 1 ? Math.trunc(raw) : 1
}

const page = ref(requestedPage())

const pageCount = computed(() => Math.max(1, Math.ceil(sorted.value.length / PAGE_SIZE)))

// A page can lose its rows from under it, when a filter narrows or an alert ends.
// Reading it clamped, rather than leaving it pointing past the end, keeps the
// list on screen.
const currentPage = computed(() => Math.min(page.value, pageCount.value))

const paged = computed(() =>
  sorted.value.slice((currentPage.value - 1) * PAGE_SIZE, currentPage.value * PAGE_SIZE),
)

// A notification links to one alert. Both the table and the cards are in the
// document for the responsive layout, so the hash is resolved to the one that
// is visible, and the page holding it is opened first.
function showLinkedAlert() {
  const prefix = '#alert-'
  if (!route.hash.startsWith(prefix)) return

  const id = Number(route.hash.slice(prefix.length))
  const index = sorted.value.findIndex((alert) => alert.id === id)
  if (index < 0) return

  page.value = Math.floor(index / PAGE_SIZE) + 1
  nextTick(() => {
    const nodes = document.querySelectorAll<HTMLElement>(`[data-alert-id="${id}"]`)
    for (const node of nodes) {
      if (node.offsetParent !== null) {
        node.scrollIntoView({ block: 'start' })
        return
      }
    }
  })
}

const firstRow = computed(() => (sorted.value.length ? (currentPage.value - 1) * PAGE_SIZE + 1 : 0))
const lastRow = computed(() => Math.min(currentPage.value * PAGE_SIZE, sorted.value.length))

// A filter, a search or a sort is a new list, so it starts at the top.
watch([channelFilter, stateFilter, search, sortKey, sortAsc], () => {
  page.value = 1
})

// What a header says about the sort, to a reader and to a screen reader alike.
function sortState(key: SortKey) {
  if (sortKey.value !== key) return 'none'
  return sortAsc.value ? 'ascending' : 'descending'
}

// The drawer the filters live in: a side panel from md up, and the same panel
// rising from the bottom on a phone, the way the catalogue's filter works.
const filtersOpen = ref(false)
const filterTrigger = ref<HTMLButtonElement | null>(null)
const filterPanel = ref<HTMLElement | null>(null)

const activeFilterCount = computed(
  () => (channelFilter.value !== '' ? 1 : 0) + (stateFilter.value !== 'all' ? 1 : 0),
)

function clearFilters() {
  channelFilter.value = ''
  stateFilter.value = 'all'
}

watch(filtersOpen, async (isOpen) => {
  if (isOpen) {
    await nextTick()
    filterPanel.value?.focus()
    return
  }
  filterTrigger.value?.focus()
})

// Everything Clear would put back: a filter or an order.
const clearable = computed(() => activeFilterCount.value > 0 || sortKey.value !== '')

// Clear puts the list back to what the page opens with. The search box is left
// alone, because a term somebody typed is their own to remove.
function clearList() {
  clearFilters()
  sortKey.value = ''
  sortAsc.value = true
}

// The URL follows the page, so the view on screen is the one that can be linked
// to. Only the search term is followed the other way, because a shared link is
// how a search usually arrives.
function syncUrl() {
  const query: Record<string, string> = {}
  if (channelFilter.value) query.channel = channelFilter.value
  if (stateFilter.value !== 'all') query.state = stateFilter.value
  if (search.value) query.q = search.value
  if (sortKey.value) {
    query.sort = sortKey.value
    if (!sortAsc.value) query.dir = 'desc'
  }
  if (currentPage.value > 1) query.page = String(currentPage.value)
  router.replace({ query })
}

let searchTimer: ReturnType<typeof setTimeout> | undefined

watch(searchInput, (value) => {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    search.value = value.trim()
    syncUrl()
  }, 250)
})

onBeforeUnmount(() => clearTimeout(searchTimer))

watch([channelFilter, stateFilter, sortKey, sortAsc, currentPage], syncUrl)

// Follow the URL when it changes from somewhere else, such as the back button.
watch(
  () => route.query.q,
  (value) => {
    const next = String(value ?? '')
    if (next !== searchInput.value.trim()) {
      searchInput.value = next
      search.value = next
    }
  },
)
</script>

<template>
  <ClientOnly>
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
                <NuxtLink to="/manage/services" class="transition-colors hover:text-primary"
                  >Admin</NuxtLink
                >
              </li>
              <li class="text-base-content/20">
                <AppIcon name="chevron-right" class="size-3.5" />
              </li>
              <li aria-current="page" class="font-medium text-base-content/70">All alerts</li>
            </ul>
          </nav>
        </div>
      </div>

      <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
        <div class="min-w-0">
          <div class="flex items-center gap-2.5">
            <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
              <AppIcon name="bell" class="size-5" />
            </span>
            <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
              All alerts
            </h1>
          </div>
          <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
            Every alert, including the ones guests left without an account. This view is read
            only: pausing, editing and deleting stay with the subscriber.
          </p>
        </div>

        <AlertBox v-if="error" tone="error" title="Could not load the alerts" class="mb-6">
          {{ error }}
        </AlertBox>

        <div v-if="loading" class="flex justify-center py-16">
          <span class="loading loading-spinner" />
        </div>

        <div
          v-else-if="!alerts.length"
          class="empty-state mt-5 rounded-2xl border border-base-300 bg-base-100 px-6 py-12 text-center shadow-sm"
        >
          <span
            class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
          >
            <AppIcon name="bell" class="size-6" />
          </span>
          <h2 class="mt-4 text-base font-bold tracking-tight">No alerts yet</h2>
          <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
            No account has subscribed to a service yet. Alerts appear here as soon as someone does.
          </p>
        </div>

        <template v-else>
          <section
            class="mt-6 rounded-2xl border border-base-300 bg-base-100 shadow-sm"
            aria-label="Alert filters"
          >
            <div
              class="flex flex-col gap-3 p-3.5 sm:flex-row sm:items-center sm:justify-between sm:p-4"
            >
              <label class="relative block min-w-0 flex-1">
                <span
                  class="pointer-events-none absolute top-1/2 left-3 z-10 -translate-y-1/2 text-base-content/35"
                >
                  <AppIcon name="search" class="size-4" />
                </span>
                <input
                  v-model="searchInput"
                  type="search"
                  class="input h-10 w-full pl-9 text-sm"
                  placeholder="Search by subscriber or service"
                  aria-label="Search alerts"
                  autocomplete="off"
                />
              </label>

              <button
                ref="filterTrigger"
                type="button"
                class="btn btn-outline btn-sm h-10 gap-2 border-base-300 bg-base-100 px-3 text-xs font-medium"
                aria-haspopup="dialog"
                aria-controls="staff-alert-filter"
                :aria-expanded="filtersOpen"
                @click="filtersOpen = true"
              >
                <AppIcon name="filter" class="size-4 text-base-content/45" />
                Filter
                <span v-if="activeFilterCount" class="badge badge-soft badge-primary badge-xs">
                  {{ activeFilterCount }}
                </span>
              </button>

              <button
                v-if="clearable"
                type="button"
                class="btn btn-text btn-sm h-10 shrink-0 gap-1.5 px-2.5 text-xs font-semibold text-primary"
                @click="clearList"
              >
                <AppIcon name="x" class="size-3.5" />Clear
              </button>
            </div>
          </section>

          <!-- A phone cannot hold five columns without scrolling sideways, so the
           table is for wide screens and the same rows are cards below. -->
          <section
            class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm"
            aria-labelledby="all-alerts-table-title"
          >
            <div
              class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5"
            >
              <div class="min-w-0">
                <h2 id="all-alerts-table-title" class="text-sm font-bold tracking-tight">
                  Alert catalogue
                </h2>
                <p class="mt-0.5 text-[11px] text-base-content/45">
                  Read-only support view across every account.
                </p>
              </div>
              <p class="text-xs font-medium text-base-content/45" aria-live="polite">
                Showing {{ sorted.length }} of {{ alerts.length }} alerts
              </p>
            </div>
            <div v-if="paged.length" class="hidden overflow-x-auto md:block">
              <table class="admin-table w-full text-left">
                <thead>
                  <tr>
                    <th
                      v-for="column in sortColumns"
                      :key="column.key"
                      :aria-sort="sortState(column.key)"
                    >
                      <button
                        type="button"
                        class="inline-flex cursor-pointer items-center gap-1.5 font-bold tracking-[0.04em] whitespace-nowrap text-base-content/50 uppercase hover:text-primary"
                        @click="sortBy(column.key)"
                      >
                        {{ column.label }}
                        <span class="sort-indicator" aria-hidden="true">
                          {{ sortKey === column.key ? (sortAsc ? '↑' : '↓') : '↕' }}
                        </span>
                      </button>
                    </th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-base-300/55">
                  <tr
                    v-for="alert in paged"
                    :data-alert-id="alert.id"
                    :key="alert.id"
                    class="scroll-mt-20 align-top"
                  >
                    <td>
                      <div class="text-xs font-semibold text-base-content">
                        {{ alert.guest ? 'Guest' : alert.subscriberName }}
                      </div>
                      <div class="mt-0.5 text-[11px] break-all text-base-content/40">
                        {{ alert.subscriberEmail }}
                      </div>
                    </td>
                    <td>
                      <NuxtLink
                        :to="serviceLink(alert)"
                        class="text-xs font-semibold text-base-content hover:text-primary"
                      >
                        {{ alert.vendorName }}
                        <span v-if="alert.vendorRegion" class="suggestion-code ml-1">
                          {{ alert.vendorRegion }}
                        </span>
                      </NuxtLink>
                      <div class="mt-1">
                        <StatusBadge :status="alert.vendorStatus" size="xs" />
                      </div>
                      <p class="mt-1 text-[11px] text-base-content/45">
                        {{ watches(alert) }}<span
                          v-if="alertHasIncidentUpdates(alert.eventKinds)"
                          class="badge badge-soft badge-info badge-xs ml-1 align-middle"
                        >Beta</span>
                      </p>
                    </td>
                    <td class="text-xs whitespace-nowrap text-base-content/55">
                      {{ arrives(alert) }}
                    </td>
                    <td class="text-xs whitespace-nowrap text-base-content/55">
                      {{ formatDate(alert.createdAt) }}
                    </td>
                    <td>
                      <span
                        class="badge badge-soft badge-xs whitespace-nowrap"
                        :class="stateOf(alert).cls"
                      >
                        {{ stateOf(alert).label }}
                      </span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <div v-if="!paged.length" class="px-6 py-16 text-center">
              <span
                class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
              >
                <AppIcon name="search" class="size-6" />
              </span>
              <h3 class="mt-4 text-base font-bold tracking-tight">
                <template v-if="search">No alerts match “{{ search }}”</template>
                <template v-else>Nothing here for those filters</template>
              </h3>
              <button
                type="button"
                class="btn btn-outline btn-sm mt-5 gap-1.5 border-base-300 bg-base-100"
                @click="clearList"
              >
                <AppIcon name="x" class="size-3.5" />Clear filters
              </button>
            </div>

            <ul v-if="paged.length" class="flex flex-col gap-3 p-3 md:hidden">
              <li
                v-for="alert in paged"
                :data-alert-id="alert.id"
                :key="alert.id"
                class="scroll-mt-20 rounded-xl border border-base-300 bg-base-100 p-4 shadow-sm"
              >
                <div class="flex items-start justify-between gap-3">
                  <div class="min-w-0">
                    <div class="text-xs font-semibold text-base-content">
                      {{ alert.guest ? 'Guest' : alert.subscriberName }}
                    </div>
                    <div class="mt-0.5 text-[11px] break-all text-base-content/40">
                      {{ alert.subscriberEmail }}
                    </div>
                  </div>
                  <span
                    class="badge badge-soft badge-xs shrink-0 whitespace-nowrap"
                    :class="stateOf(alert).cls"
                  >
                    {{ stateOf(alert).label }}
                  </span>
                </div>

                <div class="mt-3">
                  <NuxtLink
                    :to="serviceLink(alert)"
                    class="text-xs font-semibold text-base-content hover:text-primary"
                  >
                    {{ alert.vendorName }}
                    <span v-if="alert.vendorRegion" class="suggestion-code ml-1">
                      {{ alert.vendorRegion }}
                    </span>
                  </NuxtLink>
                  <div class="mt-1">
                    <StatusBadge :status="alert.vendorStatus" size="xs" />
                  </div>
                  <p class="mt-1 text-[11px] text-base-content/45">
                        {{ watches(alert) }}<span
                          v-if="alertHasIncidentUpdates(alert.eventKinds)"
                          class="badge badge-soft badge-info badge-xs ml-1 align-middle"
                        >Beta</span>
                      </p>
                </div>

                <p class="mt-2 text-xs text-base-content/55">{{ arrives(alert) }}</p>
                <p class="mt-1 text-[11px] text-base-content/40">
                  added {{ formatDate(alert.createdAt) }}
                </p>
              </li>
            </ul>

            <div
              v-if="sorted.length"
              class="flex flex-col gap-3 border-t border-base-300/70 px-4 py-3.5 text-xs text-base-content/45 sm:flex-row sm:items-center sm:justify-between sm:px-5"
            >
              <p>Showing {{ firstRow }} to {{ lastRow }} of {{ sorted.length }}</p>
              <div v-if="pageCount > 1" class="flex items-center gap-1.5">
                <button
                  type="button"
                  class="btn btn-outline btn-xs h-7 border-base-300 bg-base-100"
                  :disabled="currentPage === 1"
                  @click="page = currentPage - 1"
                >
                  Previous
                </button>
                <span
                  class="inline-flex h-7 min-w-7 items-center justify-center rounded-lg bg-primary px-2 text-[11px] font-bold text-primary-content"
                  >{{ currentPage }} / {{ pageCount }}</span
                >
                <button
                  type="button"
                  class="btn btn-outline btn-xs h-7 border-base-300 bg-base-100"
                  :disabled="currentPage === pageCount"
                  @click="page = currentPage + 1"
                >
                  Next
                </button>
              </div>
            </div>
          </section>
        </template>

        <!-- Filters apply as they are picked, so the footer count is the list
         underneath the panel already narrowed. The panel is a drawer on a wide
         screen and rises from the bottom on a phone, the same shape the
         catalogue's filter takes. -->
        <Teleport to="body">
          <div
            v-if="filtersOpen"
            class="fixed inset-0 z-50 flex items-end justify-center bg-base-300/60 md:items-stretch md:justify-end"
            role="dialog"
            aria-modal="true"
            aria-labelledby="staff-alert-filter-title"
            @click.self="filtersOpen = false"
            @keydown.esc.stop.prevent="filtersOpen = false"
          >
            <div
              id="staff-alert-filter"
              ref="filterPanel"
              tabindex="-1"
              class="flex max-h-[85vh] w-full max-w-md flex-col overflow-hidden rounded-t-box border border-base-300 bg-base-100 shadow-xl outline-none md:h-full md:max-h-none md:w-96 md:rounded-none md:rounded-l-box"
            >
              <div class="mx-auto mt-2 h-1 w-10 rounded-full bg-base-300 md:hidden" />

              <div class="flex items-center justify-between border-b border-base-300/70 px-5 py-3">
                <div>
                  <h2 id="staff-alert-filter-title" class="text-sm font-bold tracking-tight">
                    Filter alerts
                  </h2>
                  <p class="mt-0.5 text-[11px] text-base-content/45">
                    Picking one applies it to the list underneath.
                  </p>
                </div>
                <button
                  type="button"
                  class="btn btn-text btn-xs btn-circle h-7 w-7 text-base-content/40"
                  aria-label="Close"
                  @click="filtersOpen = false"
                >
                  <AppIcon name="x" class="size-4" />
                </button>
              </div>

              <div class="min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-4">
                <label class="block text-xs font-semibold text-base-content/65">
                  Arrives by
                  <select v-model="channelFilter" class="select mt-1.5 h-10 w-full text-sm">
                    <option value="">All ways</option>
                    <option
                      v-for="channel in channelOptions"
                      :key="channel.value"
                      :value="channel.value"
                    >
                      {{ channel.label }}
                    </option>
                  </select>
                </label>

                <label class="block text-xs font-semibold text-base-content/65">
                  State
                  <select v-model="stateFilter" class="select mt-1.5 h-10 w-full text-sm">
                    <option v-for="state in rowStates" :key="state.value" :value="state.value">
                      {{ state.label }}
                    </option>
                  </select>
                </label>
              </div>

              <div
                class="flex flex-wrap items-center justify-between gap-3 border-t border-base-300/70 px-5 py-3"
              >
                <button
                  type="button"
                  class="btn btn-text btn-sm h-9 px-2.5 text-xs font-semibold text-base-content/60"
                  :disabled="!activeFilterCount"
                  @click="clearFilters"
                >
                  Reset
                </button>
                <button
                  type="button"
                  class="btn btn-primary btn-sm h-9 gap-1.5"
                  @click="filtersOpen = false"
                >
                  <AppIcon name="check" class="size-3.5" />
                  Show {{ filtered.length }} alert{{ filtered.length === 1 ? '' : 's' }}
                </button>
              </div>
            </div>
          </div>
        </Teleport>
      </div>
    </div>
  </ClientOnly>
</template>

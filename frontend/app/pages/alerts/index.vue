<script setup lang="ts">
import type { AccountAlert } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Alerts', robots: 'noindex, nofollow' })

const alerts = ref<AccountAlert[]>([])
// How full the account is: the cap the API would hold it to (none for staff),
// and how many alerts are already counting against it.
const limit = ref<number | null>(null)
const used = ref(0)
const loading = ref(true)
const error = ref('')
const notice = ref('')
const busy = ref<number | null>(null)
const deleting = ref<AccountAlert | null>(null)

const atLimit = computed(() => limit.value !== null && used.value >= limit.value)

onMounted(async () => {
  await load()
  showSlackFailure()
  showDiscordFailure()
})

async function load() {
  try {
    const res = await $fetch<{ alerts: AccountAlert[]; limit: number | null; used: number }>(
      '/api/v1/auth/alerts',
    )
    alerts.value = res.alerts
    limit.value = res.limit
    used.value = res.used
  } catch (err) {
    error.value = apiError(err, 'Could not load your alerts.')
  } finally {
    loading.value = false
  }
}

// A Slack or Discord install that never made it back to an alert page ends
// here, because the callback had no alert to name. The reason is read once and
// taken out of the address, so a reload does not say it again.
function showSlackFailure() {
  if (String(route.query.slack ?? '') !== 'failed') return

  notice.value = 'Slack could not be connected. Open the alert page and try again.'
  const query = { ...route.query }
  delete query.slack
  router.replace({ query })
}

function showDiscordFailure() {
  if (String(route.query.discord ?? '') !== 'failed') return

  notice.value = 'Discord could not be connected. Open the alert page and try again.'
  const query = { ...route.query }
  delete query.discord
  router.replace({ query })
}

// Pause, resume and unsubscribe are the same change asked for three ways.
async function setState(alert: AccountAlert, state: AccountAlert['state']) {
  busy.value = alert.id
  error.value = ''

  try {
    await $fetch(`/api/v1/auth/alerts/${alert.id}`, { method: 'PATCH', body: { state } })
    await load()
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = null
  }
}

async function remove(alert: AccountAlert) {
  busy.value = alert.id
  error.value = ''

  try {
    await $fetch(`/api/v1/auth/alerts/${alert.id}`, { method: 'DELETE' })
    deleting.value = null
    await load()
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = null
  }
}

const STATE: Record<AccountAlert['state'], { label: string; cls: string }> = {
  active: { label: 'Subscribed', cls: 'badge-success' },
  paused: { label: 'Paused', cls: 'badge-warning' },
  unsubscribed: { label: 'Unsubscribed', cls: 'badge-secondary' },
}

function stateOf(alert: AccountAlert) {
  return STATE[alert.state] ?? STATE.unsubscribed
}

// What a row watches, which is not always the vendor as a whole: the bell lets
// the components of a status page be ticked off one by one, and the vendor's own
// status can be watched alongside them.
function serviceLink(alert: AccountAlert) {
  return alert.vendorVisibility === 'private'
    ? `/manage/services/${alert.vendorSlug}`
    : `/${alert.vendorSlug}`
}

function watches(alert: AccountAlert) {
  const parts = alert.wholeService ? ['The whole service'] : []
  parts.push(...(alert.components ?? []))
  const target = parts.join(' · ') || 'The whole service'
  const summary = alertEventSummary(alert.eventKinds)
  return summary ? `${target} · ${summary}` : target
}

// What a row arrives by, which is what the list says about where an alert goes:
// a row can use an address, a webhook, a chat, a Slack channel, a Discord
// channel, a Lark group, an ntfy topic, or several of them, and a row that is
// quiet or ended still says how it used to arrive. The destination itself is on
// the page for its service, beside the field that holds it.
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

function channelNames(alert: AccountAlert) {
  return (alert.channels ?? []).map((kind) => CHANNEL_LABELS[kind] ?? kind)
}

function arrives(alert: AccountAlert) {
  return channelNames(alert).join(' · ')
}

// What stops arriving when the row goes. A row that watches components is about
// those rather than about the vendor, so the confirmation says which.
function deleteMessage(alert: AccountAlert) {
  const components = alert.components ?? []
  const name = alert.vendorRegion
    ? `${alert.vendorName} (${alert.vendorRegion})`
    : alert.vendorName
  const about =
    components.length && !alert.wholeService
      ? `${components.join(', ')} on ${name}`
      : name
  return `You will not get anything about ${about} any more, and the row disappears from this list.`
}

// The controls around the table and the cards: a search, the health of the
// services being watched, the state of the rows themselves, a sort and paging.
// Each of them lives in the query string, so a view can be shared, bookmarked, or
// come back with the back button, the way the services and the users screens keep
// theirs.
const route = useRoute()
const router = useRouter()

// The state of a row is a different question from the health of the service it
// watches. A row is what an account asked to be told about, and it can be
// arriving, held back or ended. Ended is the third of those rather than something
// this screen hides, because a row that ended can be started again from here.
type RowState = 'all' | AccountAlert['state']

const rowStates: { value: RowState; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'active', label: STATE.active.label },
  { value: 'paused', label: STATE.paused.label },
  { value: 'unsubscribed', label: STATE.unsubscribed.label },
]

// ?filter=paused. A state nobody knows counts as no filter at all, so a
// hand-edited URL lands on every row rather than on an empty list.
function requestedRowState(): RowState {
  const raw = String(route.query.filter ?? 'all')
  return rowStates.some((s) => s.value === raw) ? (raw as RowState) : 'all'
}

const rowState = ref<RowState>(requestedRowState())

// ?state=degraded,partial. Several can be picked at once, so states arrive as a
// comma separated list, and one nobody knows is dropped.
const statusFilter = ref(
  String(route.query.state ?? '')
    .split(',')
    .map((state) => state.trim())
    .filter((state) => HEALTH_STATES.includes(state)),
)

// The input keeps its own value and the URL follows a beat later, so typing does
// not write an address per keystroke.
const searchInput = ref(String(route.query.q ?? ''))
const search = ref(searchInput.value.trim())

// The search narrows first, so a chip carries what the cards under it would be.
// Each tab then asks for its own state, which is what lets the lifted tabs
// count their rows before they are opened.
const searched = computed(() => {
  const needle = search.value.trim().toLowerCase()
  return alerts.value.filter((alert) => {
    if (!needle) return true
    return (
      alert.vendorName.toLowerCase().includes(needle) ||
      (alert.vendorRegion ?? '').toLowerCase().includes(needle) ||
      alert.vendorSlug.includes(needle) ||
      alert.email.toLowerCase().includes(needle) ||
      channelNames(alert).some((name) => name.toLowerCase().includes(needle)) ||
      (alert.components ?? []).some((name) => name.toLowerCase().includes(needle))
    )
  })
})

function matchedFor(state: RowState) {
  return state === 'all' ? searched.value : searched.value.filter((alert) => alert.state === state)
}

const matched = computed(() => matchedFor(rowState.value))

const rowCounts = computed(() => {
  const counts: Record<RowState, number> = {
    all: searched.value.length,
    active: 0,
    paused: 0,
    unsubscribed: 0,
  }
  for (const alert of searched.value) counts[alert.state] += 1
  return counts
})

const statusOptions = computed(() =>
  statusCounts(matched.value, (alert) => alert.vendorStatus, statusFilter.value),
)

const filtered = computed(() => {
  if (!statusFilter.value.length) return matched.value
  return matched.value.filter((alert) => statusFilter.value.includes(alert.vendorStatus))
})

// Sorting happens here rather than in the query, because every row is already in
// the page and a click should not wait for a round trip. A header sorts by itself
// first, and clicking the same one again turns it around. Until a header is
// clicked the list keeps the order the API sent, which is the newest first.
type SortKey = 'service' | 'arrives' | 'added' | 'state'

// The columns a reader compares, in the order the table shows them. The actions
// are read, not sorted.
const sortColumns: { key: SortKey; label: string }[] = [
  { key: 'service', label: 'Service' },
  { key: 'arrives', label: 'Arrives by' },
  { key: 'added', label: 'Added' },
  { key: 'state', label: 'State' },
]

// ?sort=service&dir=desc. A key nobody knows counts as no key at all, so a
// hand-edited URL lands on the default order rather than an empty list.
function requestedSort(): SortKey | '' {
  const key = String(route.query.sort ?? '')
  return sortColumns.some((col) => col.key === key) ? (key as SortKey) : ''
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

function sortField(alert: AccountAlert, key: SortKey): string | number {
  switch (key) {
    case 'service':
      return `${alert.vendorName} ${alert.vendorRegion ?? ''}`
    case 'arrives':
      return arrives(alert)
    case 'added':
      return Date.parse(alert.createdAt)
    // The state words sort into the order the toggle names them, which is what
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

// A page can lose its rows from under it, when the search narrows or a row is
// removed. Reading it clamped, rather than leaving it pointing past the end,
// keeps the list on screen.
const currentPage = computed(() => Math.min(page.value, pageCount.value))

const paged = computed(() =>
  sorted.value.slice((currentPage.value - 1) * PAGE_SIZE, currentPage.value * PAGE_SIZE),
)

const firstRow = computed(() => (sorted.value.length ? (currentPage.value - 1) * PAGE_SIZE + 1 : 0))
const lastRow = computed(() => Math.min(currentPage.value * PAGE_SIZE, sorted.value.length))

// A filter, a search or a sort is a new list, so it starts at the top.
watch([rowState, statusFilter, search, sortKey, sortAsc], () => {
  page.value = 1
})

// What a header says about the sort, to a reader and to a screen reader alike.
function sortState(key: SortKey) {
  if (sortKey.value !== key) return 'none'
  return sortAsc.value ? 'ascending' : 'descending'
}

// Everything Clear would put back: a state, a health, or an order.
const clearable = computed(
  () =>
    rowState.value !== 'all' ||
    statusFilter.value.length > 0 ||
    search.value !== '' ||
    sortKey.value !== '',
)

// Clear puts the list back to what the page opens with: every row, every health,
// the search box, and the order the API sent.
let searchTimer: ReturnType<typeof setTimeout> | undefined

function alertDotClass(status: string): string {
  switch (status) {
    case 'ok':
      return 'bg-success'
    case 'maintenance':
      return 'bg-info'
    case 'degraded':
    case 'partial':
      return 'bg-warning'
    case 'major':
      return 'bg-error'
    default:
      return 'bg-base-content/30'
  }
}

function clearList() {
  clearTimeout(searchTimer)
  rowState.value = 'all'
  statusFilter.value = []
  searchInput.value = ''
  search.value = ''
  sortKey.value = ''
  sortAsc.value = true
}

// The URL follows the page, so the view on screen is the one that can be linked
// to. Only the search term is followed the other way, because a shared link is
// how a search usually arrives. What it writes is the page on screen rather than
// the page that was asked for, so the address cannot end up pointing past the end
// of the list.
function syncUrl() {
  const query: Record<string, string> = {}
  if (rowState.value !== 'all') query.filter = rowState.value
  if (statusFilter.value.length) query.state = statusFilter.value.join(',')
  if (search.value) query.q = search.value
  if (sortKey.value) {
    query.sort = sortKey.value
    if (!sortAsc.value) query.dir = 'desc'
  }
  if (currentPage.value > 1) query.page = String(currentPage.value)
  router.replace({ query })
}

watch(searchInput, (value) => {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    search.value = value.trim()
    syncUrl()
  }, 250)
})

onBeforeUnmount(() => clearTimeout(searchTimer))

watch([rowState, statusFilter, sortKey, sortAsc, currentPage], syncUrl)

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
          <nav class="breadcrumbs overflow-x-auto py-2.5 text-xs text-base-content/45" aria-label="Breadcrumb">
            <ul class="flex items-center gap-1 whitespace-nowrap">
              <li>
                <NuxtLink to="/" class="inline-flex items-center gap-1.5 transition-colors hover:text-primary">
                  <AppIcon name="activity" class="size-3.5" />Overview
                </NuxtLink>
              </li>
              <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
              <li><NuxtLink to="/alerts/all" class="transition-colors hover:text-primary">Alerts</NuxtLink></li>
              <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
              <li aria-current="page" class="font-medium text-base-content/70">My alerts</li>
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
            <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">Alerts</h1>
          </div>
          <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
            You get a message when a service you watch changes status or reports an incident.
            Emails, chats and posts carry a link that stops them as well.
          </p>
        </div>

        <AlertBox v-if="error" tone="error" title="Could not load your alerts" class="mt-5">
          {{ error }}
        </AlertBox>
        <AlertBox v-if="notice" tone="warning" title="Notice" class="mt-5">
          {{ notice }}
        </AlertBox>
        <AlertBox v-if="atLimit" tone="warning" title="Alert limit reached" class="mt-5">
          Your account has reached its limit of {{ limit }} service{{ limit === 1 ? '' : 's' }}.
          Remove one before adding another.
        </AlertBox>

        <div v-if="loading" class="flex justify-center py-16">
          <span class="loading loading-spinner" />
        </div>

        <div v-else-if="!alerts.length" class="empty-state mt-6 rounded-2xl px-6 py-12 text-center">
          <h3 class="text-base font-semibold">You have no alerts yet</h3>
          <p class="mt-1 text-sm text-base-content/50">
            Open a service and use Get alerts on its page to add one.
          </p>
        </div>

        <template v-else>
          <section class="mt-6 rounded-2xl border border-base-300 bg-base-100 shadow-sm" aria-label="Alert filters">
            <div class="flex flex-col gap-3 p-3.5 sm:flex-row sm:items-center sm:p-4">
              <label class="relative block min-w-0 flex-1">
                <span class="pointer-events-none absolute top-1/2 left-3 z-10 -translate-y-1/2 text-base-content/35">
                  <AppIcon name="search" class="size-4" />
                </span>
                <input
                  v-model="searchInput"
                  type="search"
                  class="input h-10 w-full pl-9 text-sm"
                  placeholder="Search by service, channel, address, or component"
                  aria-label="Search alerts"
                  autocomplete="off"
                />
              </label>
              <button v-if="clearable" type="button" class="btn btn-text btn-sm h-10 shrink-0 gap-1.5 px-2.5 text-xs font-semibold text-primary" @click="clearList">
                <AppIcon name="x" class="size-3.5" />Clear
              </button>
            </div>
            <div class="flex flex-wrap items-center gap-2 border-t border-base-300/70 px-3.5 py-3 sm:px-4">
              <button
                v-for="option in statusOptions"
                :key="option.status"
                type="button"
                class="admin-status-chip"
                :aria-pressed="statusFilter.includes(option.status)"
                @click="statusFilter = statusFilter.includes(option.status) ? statusFilter.filter((s) => s !== option.status) : [...statusFilter, option.status]"
              >
                <span class="size-1.5 shrink-0 rounded-full" :class="alertDotClass(option.status)" />
                {{ statusMeta(option.status).label }}
                <span class="tabular-nums text-base-content/40">{{ option.count }}</span>
              </button>
            </div>
            <div class="border-t border-base-300/70 px-2 pt-1">
              <div class="tabs tabs-bordered detail-tabs w-full overflow-x-auto" role="tablist" aria-label="Filter by alert state">
                <button
                  v-for="s in rowStates"
                  :key="s.value"
                  type="button"
                  role="tab"
                  class="tab gap-2 whitespace-nowrap"
                  :class="rowState === s.value ? 'tab-active' : ''"
                  :aria-selected="rowState === s.value"
                  @click="rowState = s.value"
                >
                  {{ s.label }} <span class="tab-count-badge">{{ rowCounts[s.value] }}</span>
                </button>
              </div>
            </div>
          </section>

          <section class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm" aria-labelledby="alerts-table-title">
            <div class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5">
              <div class="min-w-0">
                <h2 id="alerts-table-title" class="text-sm font-bold tracking-tight">Your alerts</h2>
                <p class="mt-0.5 text-[11px] text-base-content/45">What each row watches and how it reaches you.</p>
              </div>
              <p class="text-xs font-medium text-base-content/45" aria-live="polite">
                Showing {{ sorted.length }} of {{ alerts.length }} alerts
              </p>
            </div>

            <div v-if="!paged.length" class="px-6 py-16 text-center">
              <span class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm">
                <AppIcon name="search" class="size-6" />
              </span>
              <h3 class="mt-4 text-base font-bold tracking-tight">
                <template v-if="search">No alerts match “{{ search }}”</template>
                <template v-else>Nothing here for those filters</template>
              </h3>
              <button type="button" class="btn btn-outline btn-sm mt-5 gap-1.5 border-base-300 bg-base-100" @click="clearList">
                <AppIcon name="x" class="size-3.5" />Clear filters
              </button>
            </div>

            <div v-else class="overflow-x-auto">
              <table class="admin-table w-full text-left">
                <thead>
                  <tr>
                    <th scope="col" class="min-w-[14rem]">Service</th>
                    <th scope="col" class="hidden min-w-[8rem] sm:table-cell">Arrives by</th>
                    <th scope="col" class="hidden min-w-[8rem] md:table-cell">Added</th>
                    <th scope="col" class="min-w-[7rem]">State</th>
                    <th scope="col" class="w-[7rem] text-right">Actions</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-base-300/55">
                  <tr v-for="alert in paged" :key="alert.id">
                    <td>
                      <NuxtLink :to="serviceLink(alert)" class="font-semibold leading-snug text-base-content hover:text-primary">
                        {{ alert.vendorName }}
                        <span v-if="alert.vendorRegion" class="suggestion-code ml-1">
                          {{ alert.vendorRegion }}
                        </span>
                      </NuxtLink>
                      <p class="mt-0.5 text-[11px] text-base-content/40">
                        {{ watches(alert) }}
                        <span
                          v-if="alertHasIncidentUpdates(alert.eventKinds)"
                          class="badge badge-soft badge-info badge-xs ml-1 align-middle"
                        >
                          Beta
                        </span>
                      </p>
                      <div class="mt-1"><StatusBadge :status="alert.vendorStatus" size="xs" /></div>
                    </td>
                    <td class="hidden text-xs text-base-content/55 sm:table-cell">{{ arrives(alert) }}</td>
                    <td class="hidden whitespace-nowrap text-xs text-base-content/55 md:table-cell">
                      <LocalTime :at="alert.createdAt" />
                    </td>
                    <td>
                      <span class="badge badge-soft badge-xs whitespace-nowrap" :class="stateOf(alert).cls">
                        {{ stateOf(alert).label }}
                      </span>
                    </td>
                    <td>
                      <div class="flex items-center justify-end whitespace-nowrap">
                        <AlertActions
                          :alert="alert"
                          :busy="busy === alert.id"
                          @state="setState(alert, $event)"
                          @remove="deleting = alert"
                        />
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <div v-if="sorted.length" class="flex flex-col gap-3 border-t border-base-300/70 px-4 py-3.5 text-xs text-base-content/45 sm:flex-row sm:items-center sm:justify-between sm:px-5">
              <p>Showing {{ firstRow }} to {{ lastRow }} of {{ sorted.length }}</p>
              <div v-if="pageCount > 1" class="flex items-center gap-1.5">
                <button type="button" class="btn btn-outline btn-xs h-7 border-base-300 bg-base-100" :disabled="currentPage === 1" @click="page = currentPage - 1">Previous</button>
                <span class="inline-flex h-7 min-w-7 items-center justify-center rounded-lg bg-primary px-2 text-[11px] font-bold text-primary-content">{{ currentPage }} / {{ pageCount }}</span>
                <button type="button" class="btn btn-outline btn-xs h-7 border-base-300 bg-base-100" :disabled="currentPage === pageCount" @click="page = currentPage + 1">Next</button>
              </div>
            </div>
          </section>
        </template>

        <ConfirmDialog
          v-if="deleting"
          heading="Delete this alert?"
          :message="deleteMessage(deleting)"
          confirm-label="Delete"
          :busy="busy === deleting.id"
          :error="error"
          @confirm="remove(deleting)"
          @cancel="deleting = null"
        />
      </div>
    </div>
  </ClientOnly>
</template>

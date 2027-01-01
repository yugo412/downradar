<script setup lang="ts">
import type { Vendor, VendorDetail } from '~/types/api'

interface Change {
  id: number
  vendorSlug: string
  vendorName: string
  component?: string
  from?: string
  to: string
  changedAt: string
}

interface RecentIncident {
  key: string
  vendorSlug: string
  vendorName: string
  vendorRegion: string
  vendorCategory: string
  vendorStatus: string
  name: string
  status: string
  impact?: string
  startedAt: string
  resolvedAt?: string | null
  url?: string
  degradedComponents: number
}

type SuggestionKind = 'service' | 'region' | 'monitor' | 'group' | 'all'

interface Suggestion {
  key: string
  kind: SuggestionKind
  label: string
  meta: string
  code?: string
  status?: string
  to?: string | { path: string; query?: Record<string, string> }
}

const INCIDENT_STATES = ['degraded', 'partial', 'major']
const HOME_INCIDENT_PAGE = 12

const { data, error, refresh } = await useFetch<{ vendors: Vendor[]; count: number }>(
  '/api/v1/vendors',
)

// The change feed is not drawn on the page any more. It is read to find the
// services that changed recently, which is how the newest incidents are found
// without asking every service in the catalogue for its detail.
const { data: changes, refresh: refreshChanges } = await useFetch<{ changes: Change[] }>(
  '/api/v1/changes',
  { query: { limit: 20 } },
)

const requestFetch = useRequestFetch()

// Incidents are only exposed on a service detail. Recent changes and current
// trouble narrow that down to a handful of services, so the page asks those for
// their incidents instead of fetching the whole catalogue one row at a time.
const {
  data: incidents,
  refresh: refreshIncidents,
  pending: incidentsPending,
} = await useAsyncData<RecentIncident[]>(
  'index-recent-incidents',
  async () => {
    const publicVendors = data.value?.vendors ?? []
    const bySlug = new Map(publicVendors.map((vendor) => [vendor.slug, vendor]))
    const candidates = new Map<string, Vendor>()

    for (const vendor of publicVendors) {
      if (INCIDENT_STATES.includes(vendor.status) || vendor.pinned) {
        candidates.set(vendor.slug, vendor)
      }
    }
    for (const change of (changes.value?.changes ?? []).slice(0, 20)) {
      const vendor = bySlug.get(change.vendorSlug)
      if (vendor) candidates.set(vendor.slug, vendor)
    }

    const list = [...candidates.values()].slice(0, 12)
    const details = await Promise.allSettled(
      list.map((vendor) => requestFetch<VendorDetail>(`/api/v1/vendors/${vendor.slug}`)),
    )

    const rows: RecentIncident[] = []
    details.forEach((result, index) => {
      if (result.status !== 'fulfilled') return
      const vendor = list[index]
      if (!vendor) return

      for (const incident of result.value.incidents ?? []) {
        if (!incident.startedAt) continue
        rows.push({
          key: `${vendor.slug}-${incident.sourceId}`,
          vendorSlug: vendor.slug,
          vendorName: serviceDisplayName(vendor),
          vendorRegion: serviceRegionCode(vendor),
          vendorCategory: vendor.category || 'service',
          vendorStatus: vendor.status,
          name: incident.name,
          status: incident.status,
          impact: incident.impact,
          startedAt: incident.startedAt,
          resolvedAt: incident.resolvedAt,
          url: incident.url,
          degradedComponents: vendor.scope?.affected ?? vendor.degradedComponents,
        })
      }
    })

    // A service with a burst of incidents should not fill the whole card. Keep
    // up to two open incidents and the newest resolved one per service, then
    // put the open ones first and let the newest win inside each group.
    const byVendor = new Map<string, RecentIncident[]>()
    for (const row of rows) {
      const list = byVendor.get(row.vendorSlug) ?? []
      list.push(row)
      byVendor.set(row.vendorSlug, list)
    }

    const timeOf = (incident: RecentIncident) =>
      Date.parse(incident.resolvedAt ?? incident.startedAt)

    const picked: RecentIncident[] = []
    for (const list of byVendor.values()) {
      const open = list
        .filter((incident) => !incident.resolvedAt)
        .sort((a, b) => timeOf(b) - timeOf(a))
        .slice(0, 2)
      const resolved = list
        .filter((incident) => incident.resolvedAt)
        .sort((a, b) => timeOf(b) - timeOf(a))
        .slice(0, 1)
      picked.push(...open, ...resolved)
    }

    return picked
      .sort((a, b) => {
        const aResolved = a.resolvedAt ? 1 : 0
        const bResolved = b.resolvedAt ? 1 : 0
        if (aResolved !== bResolved) return aResolved - bResolved
        return timeOf(b) - timeOf(a)
      })
      .slice(0, 6)
  },
  { default: () => [] },
)

const vendors = computed(() => data.value?.vendors ?? [])

/* ---------- Live updates ---------- */

// The socket carries each vendor the pollers write. The pulse, pinned rows, the
// active incident list and the search hints all read the same array, so one
// replacement updates them together without a reload.
const incidentRefresh = ref<ReturnType<typeof setTimeout> | undefined>(undefined)

function applyLiveVendor(summary: Vendor, statusChanged: boolean) {
  const current = data.value
  if (!current) return

  const index = current.vendors.findIndex((vendor) => vendor.slug === summary.slug)
  if (index >= 0) {
    // The event carries the whole public row, so it replaces the one on the
    // page: a pin the poll cleared is false here and has to disappear too.
    current.vendors[index] = summary
  } else {
    // A service published while the page is open joins the board here.
    current.vendors.push(summary)
  }
  data.value = { vendors: current.vendors, count: current.vendors.length }

  // Incidents live on the detail, so a status change is the only event that can
  // add or resolve one. A burst of polls is folded into one read.
  if (statusChanged) scheduleIncidentRefresh()
}

function scheduleIncidentRefresh() {
  clearTimeout(incidentRefresh.value)
  incidentRefresh.value = setTimeout(() => {
    incidentRefresh.value = undefined
    // The incident rows are picked from the change feed, so the feed is read
    // first and the details after it, in that order.
    void refreshChanges().then(() => refreshIncidents())
  }, 1500)
}

async function resync() {
  await Promise.all([refresh(), refreshChanges()])
  await refreshIncidents()
}

const {
  connected: liveConnected,
  unavailable: liveUnavailable,
} = useLiveFeed((event) => {
  if (event.type === 'vendor' && event.vendor) {
    applyLiveVendor(event.vendor, Boolean(event.statusChanged))
    return
  }
  if (event.type === 'resync') void resync()
})

onBeforeUnmount(() => clearTimeout(incidentRefresh.value))

// The pulse counts the same list the cards do. Maintenance is kept apart from
// operational because a planned window is not a healthy reading, and unknown is
// kept apart from an outage because no reading is not the same as a bad one.
const stats = computed(() => {
  let operational = 0
  let degraded = 0
  let major = 0
  let maintenance = 0
  let unknown = 0
  for (const vendor of vendors.value) {
    switch (vendor.status) {
      case 'ok':
        operational++
        break
      case 'degraded':
      case 'partial':
        degraded++
        break
      case 'major':
        major++
        break
      case 'maintenance':
        maintenance++
        break
      default:
        unknown++
    }
  }
  return { total: vendors.value.length, operational, degraded, major, maintenance, unknown }
})

function share(count: number) {
  return stats.value.total ? Math.round((count / stats.value.total) * 1000) / 10 : 0
}

const operationalShare = computed(() => share(stats.value.operational))
const pulseLabel = computed(
  () =>
    `${operationalShare.value} percent operational, ${share(stats.value.degraded)} percent degraded, ` +
    `${share(stats.value.major)} percent in major outage, ${share(stats.value.maintenance)} percent in maintenance` +
    (stats.value.unknown ? `, ${share(stats.value.unknown)} percent unknown` : ''),
)

// The newest check in the catalogue, which is the only honest "latest poll" the
// page can show: each service keeps its own lastPolledAt.
const latestPollAt = computed(() => {
  let latest = ''
  for (const vendor of vendors.value) {
    if (!vendor.lastPolledAt) continue
    if (!latest || Date.parse(vendor.lastPolledAt) > Date.parse(latest)) {
      latest = vendor.lastPolledAt
    }
  }
  return latest
})

// A provider is a status page host: every region of one cloud shares the same
// address, while two different providers do not. It is a real count from the
// catalogue rather than a hand-kept number in the page.
const providerCount = computed(() => {
  const hosts = new Set<string>()
  for (const vendor of vendors.value) {
    if (vendor.kind === 'monitor' || !vendor.url) continue
    try {
      hosts.add(new URL(vendor.url).host)
    } catch {
      // A malformed address has no host to count.
    }
  }
  return hosts.size
})

const incidentVendors = computed(() =>
  vendors.value
    .filter((v) => INCIDENT_STATES.includes(v.status))
    .sort(
      (a, b) =>
        statusAttentionRank(b) - statusAttentionRank(a) || a.name.localeCompare(b.name),
    ),
)

const visibleIncidentLimit = ref(HOME_INCIDENT_PAGE)
const visibleIncidentVendors = computed(() =>
  incidentVendors.value.slice(0, visibleIncidentLimit.value),
)
const hasMoreIncidents = computed(
  () => incidentVendors.value.length > visibleIncidentLimit.value,
)

function showMoreIncidents() {
  visibleIncidentLimit.value += HOME_INCIDENT_PAGE
}

const pinnedVendors = computed(() =>
  vendors.value
    .filter((v) => v.pinned)
    .sort((a, b) => severity(b.status) - severity(a.status) || a.name.localeCompare(b.name)),
)

// A card names the provider from the group staff put the service in, then its
// category, and finally its kind. The region code follows when the service is
// regional; a global service says so rather than leaving the line empty.
function vendorProvider(vendor: Vendor) {
  return vendor.groupName || vendor.category || (vendor.kind === 'monitor' ? 'User monitor' : 'Service')
}

function vendorRegion(vendor: Vendor) {
  return serviceRegionCode(vendor)
}

// The suggestions show the services a reader is most likely looking for: the
// pinned and incident rows, which are the ones the page is already drawing
// attention to. They are names from the API, not a hand-kept shortlist.
const searchHints = computed(() => {
  const seen = new Set<string>()
  const hints: Vendor[] = []
  for (const vendor of [...incidentVendors.value, ...pinnedVendors.value]) {
    if (seen.has(vendor.slug)) continue
    seen.add(vendor.slug)
    hints.push(vendor)
    if (hints.length === 5) break
  }
  return hints
})

/* ---------- Hero search and autocomplete ---------- */

const searchRoot = ref<HTMLElement | null>(null)
const searchField = ref<HTMLInputElement | null>(null)
const queryInput = ref('')
const suggestionsOpen = ref(false)
const activeSuggestion = ref(-1)

const suggestions = computed<Suggestion[]>(() => {
  const raw = queryInput.value.trim()
  if (!raw) return []

  const tokens = raw.toLowerCase().split(/\s+/).filter(Boolean)
  const matchText = (value: string) => tokens.every((token) => value.includes(token))

  const vendorMatches = vendors.value
    .filter((vendor) =>
      matchText(
        [
          vendor.name,
          vendor.slug,
          vendor.category ?? '',
          vendor.region ?? '',
          ...(vendor.aliases ?? []),
        ]
          .join(' ')
          .toLowerCase(),
      ),
    )
    .slice(0, 5)
    .map((vendor): Suggestion => {
      const code = serviceRegionCode(vendor)
      const kind: SuggestionKind =
        vendor.kind === 'monitor' ? 'monitor' : code ? 'region' : 'service'
      return {
        key: `vendor-${vendor.slug}`,
        kind,
        label: serviceDisplayName(vendor),
        meta: `${kind === 'region' ? 'Region' : kind === 'monitor' ? 'Monitor' : 'Service'} · ${vendorProvider(vendor)}${
          code ? ` · ${code}` : ''
        }`,
        code,
        status: vendor.status,
        to: `/${vendor.slug}`,
      }
    })

  const categories = new Map<string, number>()
  for (const vendor of vendors.value) {
    const category = (vendor.category ?? '').trim()
    if (!category) continue
    categories.set(category, (categories.get(category) ?? 0) + 1)
  }
  const groupMatches = [...categories.entries()]
    .filter(([category]) => matchText(category.toLowerCase()))
    .slice(0, 2)
    .map(
      ([category, count]): Suggestion => ({
        key: `group-${category}`,
        kind: 'group',
        label: `${category} services`,
        meta: `Group · ${count} service${count === 1 ? '' : 's'}`,
        to: { path: '/services', query: { group: category } },
      }),
    )

  return [
    ...vendorMatches,
    ...groupMatches,
    {
      key: 'all',
      kind: 'all',
      label: `View all results for “${raw}”`,
      meta: 'Open the service directory',
      to: { path: '/services', query: { q: raw } },
    },
  ]
})

// The header counts what the search actually found. The last row is the way
// into the directory rather than a result, so it stays out of the count while
// remaining part of the list the keyboard walks through.
const suggestionMatches = computed(() =>
  suggestions.value.filter((suggestion) => suggestion.kind !== 'all'),
)

function suggestionIcon(suggestion: Suggestion) {
  switch (suggestion.kind) {
    case 'region':
      return 'cloud'
    case 'group':
      return 'layers'
    case 'monitor':
      return 'radio'
    case 'all':
      return 'search'
    default:
      return 'globe'
  }
}

function openSuggestions() {
  if (!queryInput.value.trim()) {
    suggestionsOpen.value = false
    return
  }
  suggestionsOpen.value = true
  activeSuggestion.value = suggestions.value.length ? 0 : -1
}

function closeSuggestions() {
  suggestionsOpen.value = false
  activeSuggestion.value = -1
}

function onSearchInput() {
  suggestionsOpen.value = Boolean(queryInput.value.trim())
  activeSuggestion.value = suggestions.value.length ? 0 : -1
}

function onSearchKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    if (suggestionsOpen.value) {
      event.preventDefault()
      closeSuggestions()
    }
    return
  }

  if (event.key === 'Tab') {
    closeSuggestions()
    return
  }

  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    if (!suggestionsOpen.value) openSuggestions()
    if (!suggestionsOpen.value || !suggestions.value.length) return

    event.preventDefault()
    const last = suggestions.value.length - 1
    if (event.key === 'ArrowDown') {
      activeSuggestion.value = activeSuggestion.value >= last ? 0 : activeSuggestion.value + 1
    } else {
      activeSuggestion.value = activeSuggestion.value <= 0 ? last : activeSuggestion.value - 1
    }
    return
  }

  if (event.key === 'Enter' && suggestionsOpen.value) {
    event.preventDefault()
    const picked = suggestions.value[activeSuggestion.value] ?? suggestions.value[0]
    if (picked) void chooseSuggestion(picked)
  }
}

watch(suggestions, (list) => {
  if (!list.length) {
    closeSuggestions()
    return
  }
  if (activeSuggestion.value >= list.length) activeSuggestion.value = list.length - 1
})

async function chooseSuggestion(suggestion: Suggestion) {
  closeSuggestions()
  if (suggestion.to) await navigateTo(suggestion.to)
}

async function viewAllResults() {
  closeSuggestions()
  const search = queryInput.value.trim()
  await navigateTo({ path: '/services', query: search ? { q: search } : {} })
}

function clearSearch() {
  queryInput.value = ''
  closeSuggestions()
  void nextTick(() => searchField.value?.focus())
}

function onDocumentPointer(event: PointerEvent) {
  if (!searchRoot.value) return
  if (!searchRoot.value.contains(event.target as Node)) closeSuggestions()
}

onMounted(() => document.addEventListener('pointerdown', onDocumentPointer))
onBeforeUnmount(() => document.removeEventListener('pointerdown', onDocumentPointer))

/* ---------- Refresh ---------- */

const refreshing = ref(false)

async function onRefresh() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    await Promise.all([refresh(), refreshChanges()])
    await refreshIncidents()
  } finally {
    refreshing.value = false
  }
}

/* ---------- Latest incidents ---------- */

type IncidentTone = 'success' | 'warning' | 'error'

function incidentTone(incident: RecentIncident): IncidentTone {
  if (incident.resolvedAt) return 'success'
  if (
    incident.vendorStatus === 'major' ||
    ['critical', 'major'].includes((incident.impact ?? '').toLowerCase())
  ) {
    return 'error'
  }
  return 'warning'
}

function incidentLabel(incident: RecentIncident) {
  switch (incidentTone(incident)) {
    case 'success':
      return 'Resolved'
    case 'error':
      return 'Major outage'
    default:
      return 'Degraded'
  }
}

function incidentBadgeClass(incident: RecentIncident) {
  switch (incidentTone(incident)) {
    case 'success':
      return 'badge-success'
    case 'error':
      return 'badge-error'
    default:
      return 'badge-warning'
  }
}

function incidentTileClass(incident: RecentIncident) {
  switch (incidentTone(incident)) {
    case 'success':
      return 'bg-success/10 text-success'
    case 'error':
      return 'bg-error/10 text-error'
    default:
      return 'bg-warn-soft text-warn-strong'
  }
}

function incidentIcon(incident: RecentIncident) {
  switch (incidentTone(incident)) {
    case 'success':
      return 'circle-check'
    case 'error':
      return 'alert-triangle'
    default:
      return 'activity'
  }
}

function incidentTime(incident: RecentIncident) {
  return incident.resolvedAt || incident.startedAt
}

function incidentDuration(incident: RecentIncident) {
  if (!incident.resolvedAt) return ''
  const minutes = Math.max(
    1,
    Math.round((Date.parse(incident.resolvedAt) - Date.parse(incident.startedAt)) / 60000),
  )
  if (minutes < 60) return `${minutes} min`
  const hours = Math.floor(minutes / 60)
  const rest = minutes % 60
  return rest ? `${hours} h ${rest} min` : `${hours} h`
}

function incidentVendor(incident: RecentIncident) {
  return incident.vendorRegion
    ? `${incident.vendorName} (${incident.vendorRegion})`
    : incident.vendorName
}

function incidentMeta(incident: RecentIncident) {
  if (incident.resolvedAt) {
    return `${incidentVendor(incident)} · Resolved in ${incidentDuration(incident)}`
  }
  if (incident.degradedComponents > 0) {
    return `${incidentVendor(incident)} · ${incident.degradedComponents} component${
      incident.degradedComponents === 1 ? '' : 's'
    } affected`
  }
  return `${incidentVendor(incident)} · open incident`
}

function incidentHref(incident: RecentIncident) {
  return `/${incident.vendorSlug}?tab=incidents`
}

/* ---------- Developer endpoints ---------- */

const { siteUrl } = useRuntimeConfig().public
const configuredBase = siteUrl.replace(/\/+$/, '')
// The docs show the public site address even while the dev stack runs on
// localhost, because a copied endpoint has to be one a reader can call.
const docsBase = /^https?:\/\/(localhost|127\.0\.0\.1)(:\d+)?$/i.test(configuredBase)
  ? 'https://downradar.info'
  : configuredBase
const mcpEndpoint = `${docsBase}/api/v1/mcp`
const apiExample = `curl -s ${docsBase}/api/v1/vendors`
const apiResponse = `{
  "count": 2,
  "vendors": [
    {
      "slug": "cloudflare",
      "name": "Cloudflare",
      "status": "degraded",
      "components": 480,
      "degradedComponents": 53,
      "lastPolledAt": "2026-12-24T01:55:22Z"
    },
    {
      "slug": "github",
      "name": "GitHub",
      "status": "ok",
      "components": 27,
      "degradedComponents": 0,
      "lastPolledAt": "2026-12-24T01:55:20Z"
    }
  ]
}`
const mcpConfig = `{
  "mcpServers": {
    "downradar": {
      "type": "http",
      "url": "${mcpEndpoint}"
    }
  }
}`

const copiedKey = ref('')
let copyTimer: ReturnType<typeof setTimeout> | undefined

async function copyText(text: string, key: string) {
  if (!import.meta.client) return
  try {
    await navigator.clipboard.writeText(text)
    copiedKey.value = key
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
    }, 1800)
  } catch {
    // A browser that refuses the clipboard leaves the button as it was.
  }
}

onBeforeUnmount(() => clearTimeout(copyTimer))

useSeoMeta({
  title: 'Is it down right now? Live status of popular services',
  description:
    'Live status of popular services from official status pages and user-run HTTP monitors. See what is degraded before your users do.',
  ogTitle: 'DownRadar: is it down right now?',
  ogDescription:
    'Live status of popular services, from official status pages and user-run HTTP monitors.',
  ogType: 'website',
})
</script>

<template>
  <div>
    <!-- Hero -->
    <section class="hero-surface">
      <div class="hero-decor" aria-hidden="true">
        <div class="hero-grid"></div>
        <svg class="hero-rings" viewBox="0 0 720 720">
          <circle cx="360" cy="360" r="128" />
          <circle cx="360" cy="360" r="208" />
          <circle cx="360" cy="360" r="292" />
          <circle cx="360" cy="360" r="356" />
          <circle class="blip" cx="484" cy="248" r="5" />
          <circle class="blip" cx="254" cy="414" r="4" opacity=".65" />
        </svg>
      </div>

      <div class="relative z-10 mx-auto max-w-7xl px-4 pb-8 pt-6 sm:px-6 sm:pb-10 sm:pt-8 lg:px-8">
        <div class="grid items-center gap-10 lg:grid-cols-[1.15fr_0.85fr] lg:gap-14">
          <div class="min-w-0">
            <div
              class="inline-flex flex-wrap items-center gap-2 rounded-full border border-base-300 bg-base-100/85 px-3 py-1.5 text-xs font-medium text-base-content/65 shadow-sm backdrop-blur"
            >
              <span class="live-dot" aria-hidden="true"></span>
              <strong class="font-semibold text-base-content">
                {{ stats.total }} services
              </strong>
              <span
                v-if="providerCount"
                class="text-base-content/50"
                title="Distinct official status page hosts"
              >
                across {{ providerCount }} providers
              </span>
            </div>

            <h1
              class="mt-4 text-[2.6rem] font-extrabold leading-[1.04] tracking-[-0.038em] text-base-content sm:text-6xl"
            >
              Is it <span class="text-primary">down</span> right now?
            </h1>
            <p class="mt-3 max-w-xl text-base leading-relaxed text-base-content/60 sm:text-lg">
              Real-time status from official status pages and user-run HTTP monitors. See what is
              degraded before your users do. No crowdsourced guessing.
            </p>

            <div ref="searchRoot" class="relative mt-4 min-w-0">
              <form
                class="hero-search flex items-center gap-2 rounded-2xl p-2"
                role="search"
                @submit.prevent="viewAllResults"
              >
                <span
                  class="grid size-10 shrink-0 place-items-center text-base-content/35"
                  aria-hidden="true"
                >
                  <AppIcon name="search" class="size-5" />
                </span>
                <input
                  ref="searchField"
                  v-model="queryInput"
                  type="search"
                  role="combobox"
                  aria-autocomplete="list"
                  aria-haspopup="listbox"
                  aria-controls="search-suggestions"
                  :aria-expanded="suggestionsOpen ? 'true' : 'false'"
                  :aria-activedescendant="
                    suggestionsOpen && activeSuggestion >= 0
                      ? `search-suggestion-${activeSuggestion}`
                      : undefined
                  "
                  class="h-10 min-w-0 flex-1 bg-transparent text-sm font-medium text-base-content outline-none placeholder:text-base-content/40 sm:text-base"
                  placeholder="Search services or regions"
                  aria-label="Search services and regions"
                  autocomplete="off"
                  spellcheck="false"
                  @focus="openSuggestions"
                  @input="onSearchInput"
                  @keydown="onSearchKeydown"
                />
                <button
                  v-if="queryInput"
                  type="button"
                  class="btn btn-text btn-sm btn-circle"
                  aria-label="Clear search"
                  @click="clearSearch"
                >
                  <AppIcon name="x" class="size-4" />
                </button>
                <button type="submit" class="btn btn-primary h-10 rounded-xl px-4">
                  <span>Search</span>
                </button>
              </form>

              <div
                v-if="suggestionsOpen && suggestions.length"
                id="search-suggestions"
                class="search-suggestions"
                role="listbox"
                aria-label="Search suggestions"
              >
                <div
                  class="flex items-center justify-between gap-2 px-3.5 pb-1 pt-2.5 text-[10px] font-bold uppercase tracking-[0.12em] text-base-content/35"
                >
                  <span>Suggestions</span>
                  <span v-if="suggestionMatches.length">
                    {{ suggestionMatches.length }}
                    {{ suggestionMatches.length === 1 ? 'match' : 'matches' }}
                  </span>
                  <span v-else>No match</span>
                </div>
                <button
                  v-for="(suggestion, index) in suggestions"
                  :id="`search-suggestion-${index}`"
                  :key="suggestion.key"
                  type="button"
                  class="suggestion-item"
                  :class="{ 'is-active': index === activeSuggestion }"
                  role="option"
                  :aria-selected="index === activeSuggestion ? 'true' : 'false'"
                  @mouseenter="activeSuggestion = index"
                  @mousedown.prevent
                  @click="chooseSuggestion(suggestion)"
                >
                  <span
                    class="suggestion-icon"
                    :class="{
                      'is-region': suggestion.kind === 'region',
                      'is-group': suggestion.kind === 'group',
                    }"
                  >
                    <AppIcon :name="suggestionIcon(suggestion)" class="size-4" />
                  </span>
                  <span class="min-w-0 flex-1">
                    <span class="flex flex-wrap items-center gap-1.5">
                      <span
                        class="truncate text-sm font-semibold"
                        :class="suggestion.kind === 'all' ? 'text-primary' : 'text-base-content'"
                      >
                        {{ suggestion.label }}
                      </span>
                      <span v-if="suggestion.code" class="suggestion-code">
                        {{ suggestion.code }}
                      </span>
                    </span>
                    <span class="suggestion-meta">{{ suggestion.meta }}</span>
                  </span>
                  <StatusBadge
                    v-if="suggestion.status"
                    :status="suggestion.status"
                    size="xs"
                    class="shrink-0"
                  />
                </button>
                <div class="suggestion-footer">
                  <span class="inline-flex flex-wrap items-center gap-1.5">
                    <kbd class="suggestion-kbd">↑</kbd>
                    <kbd class="suggestion-kbd">↓</kbd> navigate
                    <kbd class="suggestion-kbd">Enter</kbd> select
                    <kbd class="suggestion-kbd">Esc</kbd> close
                  </span>
                  <span class="hidden sm:inline">Search the service directory</span>
                </div>
              </div>
            </div>

            <div v-if="searchHints.length" class="mt-3 flex flex-wrap items-center gap-2 text-xs">
              <span class="mr-0.5 text-base-content/40">Try:</span>
              <NuxtLink
                v-for="(hint, index) in searchHints"
                :key="hint.slug"
                :to="`/${hint.slug}`"
                class="suggestion-chip"
                :class="index >= 3 ? 'hidden sm:inline-flex' : ''"
              >
                {{ serviceDisplayName(hint) }}
              </NuxtLink>
            </div>

            <div
              class="mt-4 flex flex-wrap items-center gap-x-5 gap-y-2 text-xs text-base-content/45"
            >
              <span class="inline-flex items-center gap-1.5">
                <AppIcon name="circle-check" class="size-3.5 text-success" />
                Official status pages
              </span>
              <NuxtLink
                to="/api#mcp"
                class="inline-flex items-center gap-1.5 transition-colors hover:text-primary"
              >
                <AppIcon name="terminal" class="size-3.5" />
                MCP feature
              </NuxtLink>
              <NuxtLink
                to="/api#api"
                class="inline-flex items-center gap-1.5 transition-colors hover:text-primary"
              >
                <AppIcon name="code" class="size-3.5" />
                Public JSON API
              </NuxtLink>
            </div>
            <p class="mt-2 max-w-xl text-[11px] leading-relaxed text-base-content/40">
              Status pages are checked every 15 minutes by default, every 5 minutes while an
              incident is open, and the interval can be changed per service or profile.
            </p>
          </div>

          <div class="relative">
            <div class="pulse-card rounded-[1.35rem] p-4 sm:p-5">
              <div class="flex items-start justify-between gap-3">
                <div>
                  <h2 class="flex items-center gap-2 text-sm font-bold tracking-tight">
                    <AppIcon name="radio" class="size-4 text-primary" />
                    Network pulse
                  </h2>
                  <p class="mt-1 text-xs text-base-content/45">
                    Across {{ stats.total }} monitored {{ stats.total === 1 ? 'service' : 'services' }}
                  </p>
                </div>
              </div>

              <div class="pulse-bar mt-3.5" role="img" :aria-label="pulseLabel">
                <span
                  v-if="stats.operational"
                  :style="{ width: `${share(stats.operational)}%`, background: 'var(--color-success)' }"
                ></span>
                <span
                  v-if="stats.degraded"
                  :style="{ width: `${share(stats.degraded)}%`, background: 'var(--color-warning)' }"
                ></span>
                <span
                  v-if="stats.major"
                  :style="{ width: `${share(stats.major)}%`, background: 'var(--color-error)' }"
                ></span>
                <span
                  v-if="stats.maintenance"
                  :style="{ width: `${share(stats.maintenance)}%`, background: 'var(--color-info)' }"
                ></span>
                <span
                  v-if="stats.unknown"
                  :style="{
                    width: `${share(stats.unknown)}%`,
                    background: 'color-mix(in oklab, var(--color-base-content) 25%, transparent)',
                  }"
                ></span>
              </div>
              <div
                class="mt-2 flex items-center justify-between text-[11px] font-medium text-base-content/40"
              >
                <span>{{ stats.operational }} fully operational</span>
                <span>{{ operationalShare }}%</span>
              </div>

              <div class="mt-3.5 grid grid-cols-2 gap-2">
                <div class="pulse-stat">
                  <p
                    class="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-base-content/45"
                  >
                    <span class="size-1.5 rounded-full bg-success"></span>Operational
                  </p>
                  <p class="mt-1 text-xl font-bold tracking-tight text-base-content">
                    {{ stats.operational }}
                  </p>
                </div>
                <div class="pulse-stat">
                  <p
                    class="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-base-content/45"
                  >
                    <span class="size-1.5 rounded-full bg-warning"></span>Degraded
                  </p>
                  <p class="mt-1 text-xl font-bold tracking-tight text-base-content">
                    {{ stats.degraded }}
                  </p>
                </div>
                <div class="pulse-stat">
                  <p
                    class="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-base-content/45"
                  >
                    <span class="size-1.5 rounded-full bg-error"></span>Major outage
                  </p>
                  <p class="mt-1 text-xl font-bold tracking-tight text-base-content">
                    {{ stats.major }}
                  </p>
                </div>
                <div class="pulse-stat">
                  <p
                    class="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-base-content/45"
                  >
                    <span class="size-1.5 rounded-full bg-info"></span>Maintenance
                  </p>
                  <p class="mt-1 text-xl font-bold tracking-tight text-base-content">
                    {{ stats.maintenance }}
                  </p>
                </div>
              </div>
              <p v-if="stats.unknown" class="mt-2 text-[11px] text-base-content/40">
                {{ stats.unknown }} {{ stats.unknown === 1 ? 'service has' : 'services have' }} no
                reading yet.
              </p>

              <div
                class="mt-3.5 flex items-center justify-between gap-2 border-t border-base-300/70 pt-3 text-[11px] text-base-content/40"
              >
                <span class="inline-flex items-center gap-1.5">
                  <span class="live-dot live-dot-sm" aria-hidden="true"></span>
                  Last poll <LiveAgo :at="latestPollAt" />
                </span>
                <span
                  v-if="liveConnected"
                  class="inline-flex items-center gap-1 text-[11px] font-semibold text-success"
                  title="New poll results appear here as they arrive"
                >
                  Live
                </span>
                <button
                  v-else-if="liveUnavailable"
                  type="button"
                  class="btn btn-text btn-xs h-7 gap-1 px-2 text-[11px] font-semibold text-primary"
                  :disabled="refreshing"
                  @click="onRefresh"
                >
                  <AppIcon
                    name="refresh"
                    class="size-3.5"
                    :class="{ 'animate-spin': refreshing }"
                  />
                  Refresh
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </section>

    <AlertBox
      v-if="error"
      tone="error"
      title="Could not load the status list"
      class="mx-auto mt-4 max-w-7xl px-4 sm:px-6 lg:px-8"
    >
      The API may still be warming up.
    </AlertBox>

    <!-- Pinned services highlight (staff-curated; pins clear automatically when operational) -->
    <div
      v-if="pinnedVendors.length"
      id="pinned-services"
      class="mx-auto max-w-7xl px-4 pt-4 sm:px-6 lg:px-8"
    >
      <section
        class="detail-banner relative z-0 rounded-2xl p-3 shadow-sm sm:px-4 sm:py-3.5"
        aria-labelledby="pinned-title"
      >
        <div class="flex flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between">
          <div class="flex min-w-0 items-start gap-2.5">
            <span
              class="grid size-8 shrink-0 place-items-center rounded-lg bg-warn-soft text-warn-strong"
            >
              <AppIcon name="pin" class="size-4" />
            </span>
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <h2 id="pinned-title" class="text-sm font-bold tracking-tight text-base-content">
                  Pinned services
                </h2>
              </div>
              <p class="mt-0.5 text-[11px] leading-snug text-base-content/55 sm:text-xs">
                Pinned by the DownRadar team while a service needs attention. Every pin clears
                automatically once the service is operational again.
              </p>
            </div>
          </div>
          <div class="flex shrink-0 items-center gap-1.5 pl-10 lg:pl-0">
            <NuxtLink
              to="/services"
              class="btn btn-outline btn-xs h-7 gap-1 border-warning/30 bg-base-100/70 px-2.5 text-[11px] font-semibold text-warn-strong hover:bg-warning/10"
            >
              View all services
            </NuxtLink>
            <a
              href="#active-incidents"
              class="btn btn-text btn-xs h-7 px-2 text-[11px] font-semibold text-base-content/55"
            >
              All incidents
            </a>
          </div>
        </div>

        <div class="mt-2.5 grid gap-1.5 pl-10 sm:grid-cols-2 lg:grid-cols-3">
          <NuxtLink
            v-for="vendor in pinnedVendors"
            :key="vendor.slug"
            :to="`/${vendor.slug}`"
            class="pinned-row"
            :title="`Open ${serviceFullName(vendor)}`"
          >
            <VendorLogo :src="vendor.logoUrl" :name="vendor.name" :size="22" />
            <span class="min-w-0 flex-1 truncate text-xs">
              <span class="font-semibold text-base-content">{{ serviceDisplayName(vendor) }}</span>
              <span v-if="vendorRegion(vendor)" class="suggestion-code ml-1">
                {{ vendorRegion(vendor) }}
              </span>
              <span v-else class="ml-1 text-[10px] font-medium text-base-content/40">
                · <span class="capitalize">{{ vendorProvider(vendor) }}</span>
              </span>
            </span>
            <StatusBadge :status="vendor.status" size="xs" />
          </NuxtLink>
        </div>
      </section>
    </div>

    <!-- Active incidents (services currently reporting an issue; changes automatically) -->
    <section
      id="active-incidents"
      class="mx-auto max-w-7xl px-4 pb-10 pt-6 sm:px-6 sm:pb-12 sm:pt-7 lg:px-8"
    >
      <div class="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <div>
          <div
            class="flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-primary"
          >
            <span class="h-px w-5 bg-primary/40"></span>Happening now
          </div>
          <div class="mt-2 flex flex-wrap items-center gap-2">
            <h2 class="text-2xl font-bold tracking-[-0.03em] sm:text-3xl">Active incidents</h2>
            <span class="badge badge-soft badge-warning badge-sm gap-1">
              <span class="size-1.5 rounded-full bg-warning"></span>Auto-updated
            </span>
          </div>
          <p class="mt-2 max-w-2xl text-sm leading-relaxed text-base-content/55">
            Services currently reporting an active incident or degraded status. Confirmed
            component problems are listed first; vendor-reported rows that disagree with their
            components carry the scope beside the badge.
          </p>
        </div>
        <NuxtLink
          to="/services?sort=problems"
          class="inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
        >
          Browse all services
        </NuxtLink>
      </div>

      <template v-if="incidentVendors.length">
      <div
        class="mt-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4"
      >
        <NuxtLink
          v-for="vendor in visibleIncidentVendors"
          :key="vendor.slug"
          :to="`/${vendor.slug}`"
          class="service-card card border border-base-300 bg-base-100 shadow-sm"
        >
          <div class="card-body group gap-0 p-4">
            <div class="flex items-start justify-between gap-3">
              <div class="flex min-w-0 items-center gap-2.5">
                <VendorLogo :src="vendor.logoUrl" :name="vendor.name" :size="36" />
                <h3 class="text-sm font-semibold leading-snug">
                  {{ serviceDisplayName(vendor) }}
                </h3>
              </div>
              <StatusBadge :status="vendor.status" size="sm" class="shrink-0" />
            </div>
            <p class="mt-3 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-base-content/40">
              <span class="capitalize">{{ vendorProvider(vendor) }}</span>
              <template v-if="vendorRegion(vendor)">
                <span aria-hidden="true">·</span>
                <span class="font-mono text-[10px]">{{ vendorRegion(vendor) }}</span>
              </template>
              <template v-else>
                <span aria-hidden="true">·</span>
                <span>global</span>
              </template>
            </p>
            <p
              v-if="statusScopeLabel(vendor)"
              class="mt-1.5 text-[11px] leading-snug text-base-content/50"
            >
              {{ statusScopeLabel(vendor) }}
              <template v-if="vendor.statusSource === 'vendor'"> · vendor-reported</template>
            </p>
            <div
              v-if="vendor.statusInconsistent || vendor.statusStale"
              class="mt-2 flex flex-wrap items-center gap-1"
            >
              <span
                v-if="vendor.statusInconsistent"
                class="badge badge-soft badge-warning badge-xs font-medium"
                title="The vendor overall status differs from the component states"
              >
                Components: {{ statusMeta(vendor.derivedStatus ?? 'unknown').label }}
              </span>
              <span
                v-if="vendor.statusStale"
                class="badge badge-soft badge-ghost badge-xs font-medium"
                title="The vendor overall status has not been updated with its components"
              >
                Vendor update stale
              </span>
            </div>
            <div
              class="mt-4 flex items-center justify-between gap-2 border-t border-base-300/60 pt-3 text-[11px] text-base-content/45"
            >
              <span>
                <strong class="font-semibold text-base-content/70">
                  {{ vendor.scope?.affected ?? vendor.degradedComponents }}
                </strong>
                of {{ vendor.components }} affected
              </span>
              <span
                class="inline-flex items-center gap-1 font-medium text-base-content/55 group-hover:text-primary"
              >
                View status
              </span>
            </div>
          </div>
        </NuxtLink>
      </div>
      <div
        class="mt-5 flex flex-wrap items-center justify-between gap-3 border-t border-base-300/60 pt-4"
      >
        <span class="text-xs text-base-content/45">
          Showing {{ visibleIncidentVendors.length }} of {{ incidentVendors.length }} services
          reporting an issue.
        </span>
        <div class="flex flex-wrap items-center gap-2">
          <button
            v-if="hasMoreIncidents"
            type="button"
            class="btn btn-outline btn-xs h-8 border-base-300 bg-base-100 px-3 text-xs font-semibold"
            @click="showMoreIncidents"
          >
            Show more
          </button>
          <NuxtLink
            to="/services?sort=problems"
            class="inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
          >
            View all in directory
          </NuxtLink>
        </div>
      </div>
      </template>
      <div
        v-else-if="!vendors.length && !error"
        class="mt-6 flex items-center justify-center gap-3 py-16 opacity-70"
      >
        <span class="loading loading-spinner" />
        <span>Waiting for the first poll cycle…</span>
      </div>
      <AppEmptyState
        v-else
        title="No active incidents right now"
        description="Every monitored service is reporting normally. This list appears automatically when an incident opens."
        icon="circle-check"
        class="mt-6"
      />
    </section>

    <!-- Latest incidents -->
    <section id="incidents" class="mx-auto max-w-7xl px-4 pb-16 sm:px-6 lg:px-8">
      <div class="card border border-base-300 bg-base-100 shadow-sm">
        <div class="card-body p-5 sm:p-6">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 class="flex items-center gap-2 text-lg font-bold tracking-tight">
                <span class="relative flex size-2.5">
                  <span
                    class="absolute inline-flex h-full w-full animate-ping rounded-full bg-error opacity-40"
                  ></span>
                  <span class="relative inline-flex size-2.5 rounded-full bg-error"></span>
                </span>
                Latest incidents
              </h2>
              <p class="mt-1 text-xs text-base-content/45">
                Across the services DownRadar monitors
              </p>
            </div>
            <div class="flex items-center gap-3">
              <span
                class="hidden items-center gap-1.5 text-[11px] font-medium text-base-content/40 sm:inline-flex"
              >
                <span class="live-dot" aria-hidden="true"></span>Latest poll
              </span>
              <NuxtLink
                to="/api#api"
                class="hidden items-center gap-1 text-xs font-semibold text-primary hover:underline sm:inline-flex"
              >
                Status API
                    </NuxtLink>
            </div>
          </div>

          <div
            v-if="incidentsPending && !incidents.length"
            class="mt-4 flex items-center gap-2 text-sm text-base-content/50"
          >
            <span class="loading loading-spinner loading-xs" />
            Loading incidents…
          </div>

          <div v-else-if="incidents.length" class="mt-4 grid gap-x-8 md:grid-cols-2">
            <NuxtLink
              v-for="incident in incidents"
              :key="incident.key"
              :to="incidentHref(incident)"
              class="incident-row group flex items-start gap-3 border-b border-base-300/60 py-3.5 last:border-b-0"
            >
              <span
                class="mt-1 grid size-8 shrink-0 place-items-center rounded-lg"
                :class="incidentTileClass(incident)"
              >
                <AppIcon :name="incidentIcon(incident)" class="size-4" />
              </span>
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="badge badge-soft badge-xs gap-1" :class="incidentBadgeClass(incident)">
                    <span class="badge-dot"></span>{{ incidentLabel(incident) }}
                  </span>
                  <span class="font-mono text-[10px] text-base-content/35">
                    <LiveAgo :at="incidentTime(incident)" />
                  </span>
                </div>
                <p class="mt-1.5 text-sm font-semibold leading-snug group-hover:text-primary">
                  {{ incident.name }}
                </p>
                <p class="mt-0.5 text-xs text-base-content/45">{{ incidentMeta(incident) }}</p>
              </div>
            </NuxtLink>
          </div>

          <AppEmptyState
            v-else
            title="No recent incidents"
            description="When a monitored service reports an incident, its newest ones appear here."
            icon="activity"
            class="mt-4"
          />
        </div>
      </div>
    </section>

    <!-- Developer API & MCP -->
    <section id="developers" class="mx-auto max-w-7xl px-4 pb-16 sm:px-6 lg:px-8">
      <div>
        <div
          class="flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-primary"
        >
          <span class="h-px w-5 bg-primary/40"></span>API documentation
        </div>
        <h3 class="mt-2 text-xl font-bold tracking-tight sm:text-2xl">Status API</h3>
        <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/55">
          Read-only JSON endpoints for the whole catalogue, one service and the change feed.
        </p>

        <div class="card mt-4 border border-base-300 bg-base-100 shadow-sm">
          <div class="card-body gap-0 p-0">
            <div
              class="flex flex-col gap-4 border-b border-base-300/70 p-5 sm:flex-row sm:items-center sm:justify-between sm:p-6"
            >
              <div class="flex items-start gap-3.5">
                <span
                  class="grid size-10 shrink-0 place-items-center rounded-xl bg-primary-soft text-primary"
                >
                  <AppIcon name="code" class="size-5" />
                </span>
                <div>
                  <p class="text-sm font-bold tracking-tight text-base-content">JSON · REST</p>
                  <p class="mt-1 text-sm text-base-content/50">
                    Every answer is public and read-only. No key is required.
                  </p>
                </div>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <span class="badge badge-soft badge-success badge-sm">No key required</span>
                <NuxtLink to="/api#api" class="btn btn-outline btn-xs h-7">Full docs</NuxtLink>
              </div>
            </div>

            <div class="grid grid-cols-1 lg:grid-cols-[minmax(0,1.05fr)_minmax(0,0.95fr)]">
              <div class="min-w-0 border-b border-base-300/70 p-5 sm:p-6 lg:border-b-0 lg:border-e">
                <p class="text-xs font-bold uppercase tracking-[0.12em] text-base-content/40">
                  Endpoints
                </p>
                <div class="mt-3 space-y-2">
                  <div class="endpoint-row">
                    <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                    <div>
                      <code class="text-xs font-semibold">/api/v1/vendors</code>
                      <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                        Every monitored service with status and component counts
                      </p>
                    </div>
                  </div>
                  <div class="endpoint-row">
                    <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                    <div>
                      <code class="text-xs font-semibold">/api/v1/vendors/{slug}</code>
                      <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                        One service with summary, components, recent changes and incidents
                      </p>
                    </div>
                  </div>
                  <div class="endpoint-row">
                    <span class="badge badge-soft badge-primary badge-sm font-mono">GET</span>
                    <div>
                      <code class="text-xs font-semibold">/api/v1/changes?limit=50</code>
                      <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                        Newest status changes across every service, newest first
                      </p>
                    </div>
                  </div>
                </div>
                <p class="mt-4 text-xs leading-relaxed text-base-content/45">
                  Rate limit: 120 requests per minute per IP, burst of 30. Responses carry
                  <code class="font-mono">max-age=60</code>.
                </p>
              </div>

              <div class="min-w-0 p-5 sm:p-6">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <p class="text-xs font-bold uppercase tracking-[0.12em] text-base-content/40">
                    Example request
                  </p>
                  <span class="text-[10px] text-base-content/35">bash</span>
                </div>
                <div class="code-block mt-3">
                  <div class="code-block-head">
                    <span>GET /api/v1/vendors</span>
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 text-[10px] font-semibold text-white/60 transition-colors hover:text-white"
                      @click="copyText(apiExample, 'api-request')"
                    >
                      <AppIcon :name="copiedKey === 'api-request' ? 'check' : 'copy'" class="size-3" />
                      {{ copiedKey === 'api-request' ? 'Copied' : 'Copy' }}
                    </button>
                  </div>
                  <pre><code>{{ apiExample }}</code></pre>
                </div>

                <div class="mt-3 flex flex-wrap items-center justify-between gap-2">
                  <p class="text-xs font-bold uppercase tracking-[0.12em] text-base-content/40">
                    Example response
                  </p>
                  <span class="text-[10px] text-base-content/35">200 OK · application/json</span>
                </div>
                <div class="code-block mt-3">
                  <div class="code-block-head">
                    <span>Response</span>
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 text-[10px] font-semibold text-white/60 transition-colors hover:text-white"
                      @click="copyText(apiResponse, 'api-response')"
                    >
                      <AppIcon :name="copiedKey === 'api-response' ? 'check' : 'copy'" class="size-3" />
                      {{ copiedKey === 'api-response' ? 'Copied' : 'Copy' }}
                    </button>
                  </div>
                  <pre><code>{{ apiResponse }}</code></pre>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div class="mt-10">
        <div
          class="flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-primary"
        >
          <span class="h-px w-5 bg-primary/40"></span>MCP documentation
        </div>
        <h3 class="mt-2 text-xl font-bold tracking-tight sm:text-2xl">MCP server</h3>
        <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/55">
          A read-only Model Context Protocol connector so an AI assistant can read the same public
          status catalogue. Stateless, no signup.
        </p>

        <div class="card mt-4 border border-base-300 bg-base-100 shadow-sm">
          <div class="card-body gap-0 p-0">
            <div
              class="flex flex-col gap-4 border-b border-base-300/70 p-5 sm:flex-row sm:items-center sm:justify-between sm:p-6"
            >
              <div class="flex items-start gap-3.5">
                <span
                  class="grid size-10 shrink-0 place-items-center rounded-xl bg-primary-soft text-primary"
                >
                  <AppIcon name="radio" class="size-5" />
                </span>
                <div>
                  <p class="text-sm font-bold tracking-tight text-base-content">Streamable HTTP</p>
                  <p class="mt-1 text-sm text-base-content/50">
                    The endpoint is stateless and answers with JSON.
                  </p>
                </div>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <span class="badge badge-soft badge-info badge-sm">Read-only</span>
                <NuxtLink to="/api#mcp" class="btn btn-outline btn-xs h-7">MCP docs</NuxtLink>
              </div>
            </div>

            <div class="grid grid-cols-1 lg:grid-cols-[minmax(0,1.05fr)_minmax(0,0.95fr)]">
              <div class="min-w-0 border-b border-base-300/70 p-5 sm:p-6 lg:border-b-0 lg:border-e">
                <p class="text-xs font-bold uppercase tracking-[0.12em] text-base-content/40">
                  Endpoint
                </p>
                <div class="endpoint-row mt-3">
                  <span class="badge badge-soft badge-primary badge-sm font-mono">POST</span>
                  <div>
                    <code class="break-all text-xs font-semibold">{{ mcpEndpoint }}</code>
                    <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                      Stateless Streamable HTTP endpoint; the same read budget as the JSON API
                    </p>
                  </div>
                </div>

                <p class="mt-4 text-xs leading-relaxed text-base-content/45">
                  The endpoint shares the read budget of the JSON API, counted per caller IP.
                </p>

                <div class="mt-3 flex flex-wrap items-center justify-between gap-2">
                  <p class="text-xs font-bold uppercase tracking-[0.12em] text-base-content/40">
                    Client configuration
                  </p>
                  <span class="text-[10px] text-base-content/35">mcp.json</span>
                </div>
                <div class="code-block mt-3">
                  <div class="code-block-head">
                    <span>mcp.json</span>
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 text-[10px] font-semibold text-white/60 transition-colors hover:text-white"
                      @click="copyText(mcpConfig, 'mcp-config')"
                    >
                      <AppIcon :name="copiedKey === 'mcp-config' ? 'check' : 'copy'" class="size-3" />
                      {{ copiedKey === 'mcp-config' ? 'Copied' : 'Copy' }}
                    </button>
                  </div>
                  <pre><code>{{ mcpConfig }}</code></pre>
                </div>
              </div>

              <div class="min-w-0 p-5 sm:p-6">
                <p class="text-xs font-bold uppercase tracking-[0.12em] text-base-content/40">
                  Tools offered
                </p>
                <div class="mt-3 grid gap-2 sm:grid-cols-2">
                  <div class="mcp-tool">
                    <p class="flex flex-wrap items-center gap-2">
                      <code class="text-xs font-semibold">list_vendors</code>
                      <span class="text-[10px] uppercase tracking-wide text-base-content/40">no arguments</span>
                    </p>
                    <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                      Every monitored service with its slug, status, component count and last check.
                    </p>
                  </div>
                  <div class="mcp-tool">
                    <p class="flex flex-wrap items-center gap-2">
                      <code class="text-xs font-semibold">search_vendors</code>
                      <span class="text-[10px] uppercase tracking-wide text-base-content/40">query · status</span>
                    </p>
                    <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                      Finds a service by name or filters the catalogue by current status.
                    </p>
                  </div>
                  <div class="mcp-tool">
                    <p class="flex flex-wrap items-center gap-2">
                      <code class="text-xs font-semibold">get_vendor</code>
                      <span class="text-[10px] uppercase tracking-wide text-base-content/40">slug</span>
                    </p>
                    <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                      One service with its generated summary, components and open or recent incidents.
                    </p>
                  </div>
                  <div class="mcp-tool">
                    <p class="flex flex-wrap items-center gap-2">
                      <code class="text-xs font-semibold">recent_changes</code>
                      <span class="text-[10px] uppercase tracking-wide text-base-content/40">limit</span>
                    </p>
                    <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                      The newest status changes across every service, newest first.
                    </p>
                  </div>
                </div>

                <p class="mt-4 rounded-xl border border-base-300/70 bg-base-200/35 p-3.5 text-xs leading-relaxed text-base-content/50">
                  Example prompt: “Use downradar search_vendors with status degraded, then get_vendor
                  for the worst one.”
                </p>
              </div>
            </div>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

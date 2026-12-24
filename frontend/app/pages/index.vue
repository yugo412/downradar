<script setup lang="ts">
import type { AccountAlert, Vendor } from '~/types/api'

interface Change {
  id: number
  vendorSlug: string
  vendorName: string
  component?: string
  from?: string
  to: string
  changedAt: string
}

type SuggestionKind = 'service' | 'region' | 'monitor' | 'group' | 'all'

interface Suggestion {
  key: string
  kind: SuggestionKind
  label: string
  meta: string
  code?: string
  status?: string
  href?: string
  query?: string
}

const { data, error, refresh, pending } = await useFetch<{ vendors: Vendor[]; count: number }>(
  '/api/v1/vendors',
)

const { data: changes, refresh: refreshChanges } = await useFetch<{ changes: Change[] }>(
  '/api/v1/changes',
  { query: { limit: 6 } },
)

// The catalogue is rendered on the server and then cached for a minute, so a
// private service must never be part of it: the owner's own services are
// fetched and merged in the browser instead. A cached page therefore stays
// public, no matter who loaded it.
const { user, loaded } = useAuth()
const myVendors = ref<Vendor[]>([])

watch(
  [loaded, user],
  async () => {
    if (!loaded.value || !user.value) {
      myVendors.value = []
      return
    }
    try {
      const res = await $fetch<{ vendors: Vendor[] }>('/api/v1/services/mine')
      myVendors.value = res.vendors
    } catch {
      myVendors.value = []
    }
  },
  { immediate: true },
)

const catalogueSlugs = computed(() => new Set((data.value?.vendors ?? []).map((v) => v.slug)))

// The services this account added, private or published: a card for one of them
// opens the owner's own view of it, which is where the fetch log and the edit
// button are. One of them that is not in the catalogue is the private one, and
// its card says so.
const ownedSlugs = computed(() => new Set(myVendors.value.map((v) => v.slug)))

const privateSlugs = computed(
  () =>
    new Set(
      myVendors.value.filter((v) => !catalogueSlugs.value.has(v.slug)).map((v) => v.slug),
    ),
)

// A row that is in the catalogue has a public page, so its card goes there even
// when the reader owns it. Only a private row, which has no public page, opens
// the signed in view.
function vendorLink(v: Vendor) {
  return privateSlugs.value.has(v.slug) ? `/services/${v.slug}` : `/${v.slug}`
}

// How a card says the person reading it already watches that service: the bell
// the site marks an alert with, in the colour of what the alert is doing. A
// paused alert is still an alert, so the bell stays and says which it is.
const marks = ref<Map<string, { label: string; cls: string }>>(new Map())

const MARKS: Record<string, { label: string; cls: string }> = {
  active: { label: 'You get alerts for this service', cls: 'text-success' },
  paused: { label: 'Your alerts for this service are paused', cls: 'opacity-40' },
}

// Read from the account's own alerts once the page is up, because the catalogue
// itself is cached and served to everyone: nothing about one account can be in
// that HTML.
watch(
  [loaded, user],
  async () => {
    if (!loaded.value || !user.value) {
      marks.value = new Map()
      return
    }
    try {
      const res = await $fetch<{ alerts: AccountAlert[] }>('/api/v1/auth/alerts')
      const next = new Map<string, { label: string; cls: string }>()
      for (const alert of res.alerts) {
        // A row that was ended is not something they are watching any more.
        const mark = alert.state === 'unsubscribed' ? undefined : MARKS[alert.state]
        if (mark) next.set(alert.vendorSlug, mark)
      }
      marks.value = next
    } catch {
      // Nothing worth saying on the index: the cards go on without a bell.
      marks.value = new Map()
    }
  },
  { immediate: true },
)

const route = useRoute()
const router = useRouter()

// The chips and the order live in the query string, the way the services and the
// users screens keep theirs, so a view can be shared, bookmarked or come back with
// the back button. Whatever the URL carries when the page opens is what the list
// starts with.
function chosenStates(raw: unknown): string[] {
  return String(raw ?? '')
    .split(',')
    .map((state) => state.trim())
    .filter((state) => HEALTH_STATES.includes(state))
}

// ?state=degraded,partial. A state nobody knows is dropped, so a hand-edited URL
// narrows to what the page can show rather than to an empty list.
const statusFilter = ref(chosenStates(route.query.state))

// Worst first is what the page opens with; ?sort=name is the alphabetical order
// the toggle turns on.
const worstFirst = ref(String(route.query.sort ?? '') !== 'name')

// Narrowing to the services the person already watches. Unlike the chips beside
// it this one is not in the address: the bells are read from the account's own
// alerts in the browser, and a link carrying it would narrow to whoever opened
// it, or to nothing at all for a guest. It is dropped with a reload instead.
const subscribedOnly = ref(false)

// The same kind of chip for the services this account added, with the same
// reason for staying out of the address.
const mineOnly = ref(false)

// Signing out leaves nothing to narrow to, and a filter left on would empty the
// page with no chip in sight to turn it off.
watch(user, () => {
  subscribedOnly.value = false
  mineOnly.value = false
})

// The desktop chip row's reset drops the state chips; these two are not states,
// so they are dropped here. The mobile sheet clears all three itself.
function clearChips() {
  subscribedOnly.value = false
  mineOnly.value = false
}

// The inputs are bound to a local ref, not to the route query. The address is
// written asynchronously, so reading the value back from the URL while typing
// re-renders the field with a stale value and swallows keystrokes. The URL is
// updated separately and debounced, so a search is still shareable.
const queryInput = ref(String(route.query.q ?? ''))
const query = computed(() => queryInput.value)

// The URL follows the page, so the view on screen is the one that can be linked
// to. The default order is left out, so a plain view keeps a plain address, and
// nothing is written when the address already says what the page shows.
function syncUrl() {
  const params: Record<string, string> = {}
  const search = queryInput.value.trim()
  if (search) params.q = search
  if (statusFilter.value.length) params.state = statusFilter.value.join(',')
  if (!worstFirst.value) params.sort = 'name'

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

watch([statusFilter, worstFirst], syncUrl)

// Follow the URL when it changes from somewhere else, such as the back button or
// a shared link, without fighting the clicks and the typing above. Each one is
// compared before it is written, or the page would answer its own replace with
// another one.
watch(
  () => route.query,
  (value) => {
    const search = String(value.q ?? '')
    if (search !== queryInput.value.trim()) queryInput.value = search

    const states = chosenStates(value.state)
    if (states.join(',') !== statusFilter.value.join(',')) statusFilter.value = states

    const worst = String(value.sort ?? '') !== 'name'
    if (worst !== worstFirst.value) worstFirst.value = worst
  },
)

const vendors = computed<Vendor[]>(() => {
  const catalogue = data.value?.vendors ?? []
  // A service the viewer published is in the catalogue and in their own list.
  // The catalogue copy is the one that keeps it from being drawn twice.
  return [...catalogue, ...myVendors.value.filter((v) => !catalogueSlugs.value.has(v.slug))]
})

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

const monitorCount = computed(() => vendors.value.filter((v) => v.kind === 'monitor').length)

const INCIDENT_STATES = ['degraded', 'partial', 'major']

const incidentVendors = computed(() =>
  vendors.value
    .filter((v) => INCIDENT_STATES.includes(v.status))
    .sort((a, b) => severity(b.status) - severity(a.status) || a.name.localeCompare(b.name)),
)

const pinnedVendors = computed(() =>
  vendors.value
    .filter((v) => v.pinned)
    .sort((a, b) => severity(b.status) - severity(a.status) || a.name.localeCompare(b.name)),
)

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

function matchesQuery(vendor: Vendor, raw: string) {
  const q = raw.trim().toLowerCase()
  if (!q) return true
  return (
    vendor.name.toLowerCase().includes(q) ||
    vendor.slug.includes(q) ||
    (vendor.category ?? '').toLowerCase().includes(q) ||
    (vendor.aliases ?? []).some((alias) => alias.toLowerCase().includes(q))
  )
}

const activeIncidents = computed(() =>
  incidentVendors.value.filter((vendor) => matchesQuery(vendor, query.value)),
)

// The search and the state chips cover the whole catalogue. Pinned rows are
// drawn in their own highlight above, but they are still part of the counts:
// otherwise the cards would say 300 while the chips under them added up to 298.
const searched = computed(() => vendors.value.filter((vendor) => matchesQuery(vendor, query.value)))
const boardVendors = computed(() => searched.value.filter((vendor) => !vendor.pinned))

// A service that only matches because it is pinned has no card in the board
// below; saying so is clearer than an empty state that blames the filters.
const onlyPinnedMatch = computed(() => !boardVendors.value.length && searched.value.length > 0)

// The badge counts are counted after the search, so the number next to a state
// always agrees with the cards underneath it.
const statusOptions = computed(() =>
  statusCounts(boardVendors.value, (v) => v.status, statusFilter.value),
)

// The Subscribed chip carries the same kind of number: the services in this list
// that the person is watching, which is what picking it leaves on screen.
const subscribedCount = computed(
  () => boardVendors.value.filter((v) => marks.value.has(v.slug)).length,
)

const mineCount = computed(
  () => boardVendors.value.filter((v) => ownedSlugs.value.has(v.slug)).length,
)

function visibleVendors(list: Vendor[]) {
  let base = list
  if (statusFilter.value.length) {
    base = base.filter((v) => statusFilter.value.includes(v.status))
  }
  if (subscribedOnly.value) {
    base = base.filter((v) => marks.value.has(v.slug))
  }
  if (mineOnly.value) {
    base = base.filter((v) => ownedSlugs.value.has(v.slug))
  }

  const sorted = [...base].sort((a, b) =>
    worstFirst.value
      ? severity(b.status) - severity(a.status) || a.name.localeCompare(b.name)
      : a.name.localeCompare(b.name),
  )

  // The mark is carried on the card itself, so a card asks for it once rather
  // than looking the same service up again in the template.
  return sorted.map((vendor) => ({ ...vendor, mark: marks.value.get(vendor.slug) ?? null }))
}

const visible = computed(() => visibleVendors(boardVendors.value))
const shownCount = computed(() => visible.value.length)

// A card saying "no match" under a filter that is out of sight is a puzzle, so
// the pick that emptied the list is named, along with what to do about it.
const emptyTitle = computed(() => {
  if (onlyPinnedMatch.value) return 'The matching service is pinned above'
  if (subscribedOnly.value || mineOnly.value) return 'No service here matches the filters you picked'
  return 'No service is in the states you picked'
})

const emptyHint = computed(() => {
  if (onlyPinnedMatch.value) {
    return 'Clear the search to see the rest of the catalogue, or open the highlighted service above.'
  }

  const picked = [subscribedOnly.value ? 'Subscribed' : '', mineOnly.value ? 'My services' : '']
    .filter(Boolean)
    .join(' or ')

  if (picked && statusFilter.value.length) {
    return `Clear the status filter or ${picked} to see the rest of the catalogue.`
  }
  if (subscribedOnly.value) {
    return 'You are not watching any of these yet. Open one and use its bell to follow it.'
  }
  if (mineOnly.value) {
    return 'You have not added a service yet. Add one and it appears here once its page can be read.'
  }
  return 'Clear the status filter to see the rest of the catalogue.'
})

const activeEmpty = computed(() =>
  query.value.trim()
    ? {
        title: 'No active incident matches your search',
        description: 'Clear the search to see every service that is currently reporting an issue.',
      }
    : {
        title: 'No active incidents right now',
        description:
          'Every monitored service is reporting normally. This list appears automatically when an incident opens.',
      },
)

const recentChanges = computed(() => changes.value?.changes ?? [])

function changeTitle(change: Change) {
  return change.component ? `${change.vendorName} · ${change.component}` : change.vendorName
}

/* ---------- Hero search and autocomplete ---------- */

const searchRoot = ref<HTMLElement | null>(null)
const searchField = ref<HTMLInputElement | null>(null)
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
        [vendor.name, vendor.slug, vendor.category ?? '', ...(vendor.aliases ?? [])]
          .join(' ')
          .toLowerCase(),
      ),
    )
    .slice(0, 5)
    .map((vendor): Suggestion => {
      const code = regionCode(vendor.name)
      const kind: SuggestionKind =
        vendor.kind === 'monitor' ? 'monitor' : code ? 'region' : 'service'
      const category = vendor.kind === 'monitor' ? 'User monitor' : vendor.category || 'Service'
      return {
        key: `vendor-${vendor.slug}`,
        kind,
        label: vendor.name,
        meta: `${kind === 'region' ? 'Region' : kind === 'monitor' ? 'Monitor' : 'Service'} · ${category}${
          code ? ` · ${code}` : ''
        }`,
        code,
        status: vendor.status,
        href: vendorLink(vendor),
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
        query: category,
      }),
    )

  return [
    ...vendorMatches,
    ...groupMatches,
    {
      key: 'all',
      kind: 'all',
      label: `View all results for “${raw}”`,
      meta: 'Filter the monitored services below',
      query: raw,
    },
  ]
})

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

function scrollToSection(id: string) {
  if (!import.meta.client) return
  document.getElementById(id)?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

async function chooseSuggestion(suggestion: Suggestion) {
  closeSuggestions()
  if (suggestion.href) {
    await navigateTo(suggestion.href)
    return
  }
  if (suggestion.query) queryInput.value = suggestion.query
  await nextTick()
  scrollToSection('all-services')
}

function viewAllResults() {
  closeSuggestions()
  void nextTick(() => scrollToSection('all-services'))
}

function setSearch(value: string) {
  queryInput.value = value
  closeSuggestions()
  void nextTick(() => scrollToSection('all-services'))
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

/* ---------- Refresh and suggestion form ---------- */

const refreshing = ref(false)

async function onRefresh() {
  if (refreshing.value || pending.value) return
  refreshing.value = true
  try {
    await Promise.all([refresh(), refreshChanges()])
  } finally {
    refreshing.value = false
  }
}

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

watch(query, () => {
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
    const data = (err as { data?: { error?: string; vendorSlug?: string } })?.data

    if (data?.vendorSlug) {
      suggestState.value = 'exists'
      suggestMessage.value = errorMessage(data.error, 'That service has already been suggested.')
      suggestLink.value = `/${data.vendorSlug}`
    } else {
      suggestState.value = 'error'
      suggestMessage.value = errorMessage(
        data?.error,
        'Could not send the suggestion. Please try again.',
      )
    }
  }
}

/* ---------- Developer endpoints ---------- */

const { siteUrl } = useRuntimeConfig().public
const apiBase = siteUrl.replace(/\/+$/, '')
const mcpEndpoint = `${apiBase}/api/v1/mcp`
const mcpConfig = `{
  "mcpServers": {
    "downradar": {
      "type": "http",
      "url": "${mcpEndpoint}"
    }
  }
}`

useSeoMeta({
  title: 'Is it down right now? Live status of popular services',
  description:
    'Live status of popular services from official status pages and user-run HTTP monitors. See what is degraded before your users do.',
  ogTitle: 'DownRadar — is it down right now?',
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
          <div>
            <div
              class="inline-flex flex-wrap items-center gap-2 rounded-full border border-base-300 bg-base-100/85 px-3 py-1.5 text-xs font-medium text-base-content/65 shadow-sm backdrop-blur"
            >
              <span class="live-dot" aria-hidden="true"></span>
              <span :title="formatDate(latestPollAt)">
                Latest poll <LiveAgo :at="latestPollAt" />
              </span>
              <span class="text-base-content/30" aria-hidden="true">·</span>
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
              degraded before your users do — no crowdsourced guessing.
            </p>

            <div ref="searchRoot" class="relative mt-4">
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
                <button type="submit" class="btn btn-primary h-10 gap-1.5 rounded-xl px-4">
                  <span class="hidden sm:inline">Search</span>
                  <AppIcon name="arrow-right" class="size-4" />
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
                  <span>{{ suggestions.length }} {{ suggestions.length === 1 ? 'match' : 'matches' }}</span>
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
                  <AppIcon
                    :name="suggestion.kind === 'all' ? 'arrow-right' : 'arrow-up-right'"
                    class="size-3.5 shrink-0 text-base-content/20"
                  />
                </button>
                <div class="suggestion-footer">
                  <span class="inline-flex flex-wrap items-center gap-1.5">
                    <kbd class="suggestion-kbd">↑</kbd>
                    <kbd class="suggestion-kbd">↓</kbd> navigate
                    <kbd class="suggestion-kbd">Enter</kbd> select
                    <kbd class="suggestion-kbd">Esc</kbd> close
                  </span>
                  <span class="hidden sm:inline">Search the whole catalogue</span>
                </div>
              </div>
            </div>

            <div v-if="searchHints.length" class="mt-3 flex flex-wrap items-center gap-2 text-xs">
              <span class="mr-0.5 text-base-content/40">Try:</span>
              <button
                v-for="hint in searchHints"
                :key="hint.slug"
                type="button"
                class="suggestion-chip"
                @click="setSearch(hint.name)"
              >
                {{ nameWithoutRegion(hint.name) }}
              </button>
            </div>

            <div
              class="mt-4 flex flex-wrap items-center gap-x-5 gap-y-2 text-xs text-base-content/45"
            >
              <span class="inline-flex items-center gap-1.5">
                <AppIcon name="circle-check" class="size-3.5 text-success" />
                Official status pages
              </span>
              <NuxtLink
                v-if="monitorCount"
                to="/monitors"
                class="inline-flex items-center gap-1.5 transition-colors hover:text-primary"
              >
                <AppIcon name="radio" class="size-3.5" />
                {{ monitorCount }} user {{ monitorCount === 1 ? 'monitor' : 'monitors' }}
              </NuxtLink>
              <NuxtLink
                to="/api"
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
                <span class="badge badge-soft badge-success badge-sm gap-1.5">
                  <span class="live-dot live-dot-sm"></span>Latest poll
                </span>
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
                  <AppIcon name="clock" class="size-3.5" />
                  Last poll <LiveAgo :at="latestPollAt" />
                </span>
                <button
                  type="button"
                  class="btn btn-text btn-xs h-7 gap-1 px-2 text-[11px] font-semibold text-primary"
                  :disabled="pending || refreshing"
                  @click="onRefresh"
                >
                  <AppIcon
                    name="refresh"
                    class="size-3.5"
                    :class="{ 'animate-spin': pending || refreshing }"
                  />
                  Refresh
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </section>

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
                <span class="badge badge-soft badge-warning badge-xs gap-1">
                  <span class="badge-dot"></span>Pinned
                </span>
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
            <a
              href="#all-services"
              class="btn btn-outline btn-xs h-7 gap-1 border-warning/30 bg-base-100/70 px-2.5 text-[11px] font-semibold text-warn-strong hover:bg-warning/10"
            >
              View all services
              <AppIcon name="arrow-right" class="size-3" />
            </a>
            <a
              href="#active-incidents"
              class="btn btn-text btn-xs h-7 px-2 text-[11px] font-semibold text-base-content/55"
            >
              All incidents
            </a>
          </div>
        </div>

        <div class="mt-2.5 grid gap-1.5 sm:grid-cols-2 lg:grid-cols-3">
          <NuxtLink
            v-for="vendor in pinnedVendors"
            :key="vendor.slug"
            :to="vendorLink(vendor)"
            class="pinned-row"
            :title="`Open ${vendor.name}`"
          >
            <VendorLogo :src="vendor.logoUrl" :name="vendor.name" :size="22" />
            <span class="min-w-0 flex-1 truncate text-xs">
              <span class="font-semibold text-base-content">{{ nameWithoutRegion(vendor.name) }}</span>
              <span
                v-if="regionCode(vendor.name)"
                class="ml-1 font-mono text-[10px] font-medium text-base-content/45"
              >
                ({{ regionCode(vendor.name) }})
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
            Services currently reporting an active incident or degraded status. This list changes
            automatically as incidents open and resolve — nothing here is hand-picked or pinned.
          </p>
        </div>
        <a
          href="#all-services"
          class="inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
        >
          Browse all services
          <AppIcon name="arrow-right" class="size-3.5" />
        </a>
      </div>

      <div
        v-if="activeIncidents.length"
        class="mt-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4"
      >
        <NuxtLink
          v-for="vendor in activeIncidents"
          :key="vendor.slug"
          :to="vendorLink(vendor)"
          class="service-card card border border-base-300 bg-base-100 shadow-sm"
        >
          <div class="card-body group gap-0 p-4">
            <div class="flex items-start justify-between gap-3">
              <div class="flex min-w-0 items-center gap-2.5">
                <VendorLogo :src="vendor.logoUrl" :name="vendor.name" :size="36" />
                <h3 class="text-sm font-semibold leading-snug">
                  {{ nameWithoutRegion(vendor.name) }}
                </h3>
              </div>
              <StatusBadge :status="vendor.status" size="sm" class="shrink-0" />
            </div>
            <p class="mt-3 text-xs text-base-content/40">
              {{ vendor.kind === 'monitor' ? 'User monitor' : vendor.category || 'service' }}
              <template v-if="regionCode(vendor.name)">
                · <span class="font-mono text-[10px]">{{ regionCode(vendor.name) }}</span>
              </template>
            </p>
            <div
              class="mt-4 flex items-center justify-between gap-2 border-t border-base-300/60 pt-3 text-[11px] text-base-content/45"
            >
              <span>
                <strong class="font-semibold text-base-content/70">{{ vendor.components }}</strong>
                components
              </span>
              <span
                class="inline-flex items-center gap-1 font-medium text-base-content/55 group-hover:text-primary"
              >
                View status
                <AppIcon name="arrow-up-right" class="size-3" />
              </span>
            </div>
          </div>
        </NuxtLink>
      </div>
      <AppEmptyState
        v-else
        :title="activeEmpty.title"
        :description="activeEmpty.description"
        icon="circle-check"
        class="mt-6"
      />
    </section>

    <!-- Latest status changes -->
    <section class="mx-auto max-w-7xl px-4 pb-16 sm:px-6 lg:px-8">
      <div class="card border border-base-300 bg-base-100 shadow-sm">
        <div class="card-body p-5 sm:p-6">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 class="flex items-center gap-2 text-lg font-bold tracking-tight">
                <AppIcon name="activity" class="size-4 text-primary" />
                Latest status changes
              </h2>
              <p class="mt-1 text-xs text-base-content/45">
                Across the services DownRadar monitors
              </p>
            </div>
            <span class="inline-flex items-center gap-1.5 text-[11px] font-medium text-base-content/40">
              <span class="live-dot live-dot-sm"></span>
              Latest poll <LiveAgo :at="latestPollAt" />
            </span>
          </div>

          <div v-if="recentChanges.length" class="mt-4 grid gap-x-8 md:grid-cols-2">
            <NuxtLink
              v-for="change in recentChanges"
              :key="change.id"
              :to="`/${change.vendorSlug}`"
              class="group flex gap-3 border-b border-base-300/55 py-3 last:border-b-0"
            >
              <StatusBadge :status="change.to" size="xs" class="mt-0.5 shrink-0" />
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2 text-[11px] text-base-content/45">
                  <span><LiveAgo :at="change.changedAt" /></span>
                  <span aria-hidden="true">·</span>
                  <span>{{ statusMeta(change.from || 'unknown').label }} → {{ statusMeta(change.to).label }}</span>
                </div>
                <p class="mt-1.5 text-sm font-semibold leading-snug group-hover:text-primary">
                  {{ changeTitle(change) }}
                </p>
              </div>
              <AppIcon
                name="arrow-up-right"
                class="mt-1 size-3.5 shrink-0 text-base-content/20 group-hover:text-primary"
              />
            </NuxtLink>
          </div>
          <p v-else class="mt-4 text-sm text-base-content/55">
            No status change has been recorded yet.
          </p>
        </div>
      </div>
    </section>

    <!-- All monitored services: the searchable board the page has always had -->
    <section id="all-services" class="mx-auto max-w-7xl px-4 pb-16 sm:px-6 lg:px-8">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <div>
          <div
            class="flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-primary"
          >
            <span class="h-px w-5 bg-primary/40"></span>Catalogue
          </div>
          <h2 class="mt-2 text-2xl font-bold tracking-[-0.03em] sm:text-3xl">
            All monitored services
          </h2>
          <p class="mt-2 max-w-2xl text-sm leading-relaxed text-base-content/55">
            Every public service DownRadar monitors. Search, filter by state, and sort; staff pins
            stay in the highlight above.
          </p>
        </div>
        <NuxtLink
          to="/monitors"
          class="inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
        >
          Browse user monitors
          <AppIcon name="arrow-right" class="size-3.5" />
        </NuxtLink>
      </div>

      <div class="mt-6 flex flex-col gap-3">
        <div class="flex flex-col gap-2 md:flex-row md:items-center">
          <div class="relative w-full md:max-w-sm">
            <AppIcon
              name="search"
              class="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-base-content/40"
            />
            <input
              v-model="queryInput"
              type="search"
              placeholder="Search a service, e.g. strava"
              aria-label="Search the service catalogue"
              class="input w-full pl-9"
            />
          </div>

          <div role="group" aria-label="Sort services" class="join w-full md:w-auto">
            <button
              type="button"
              class="btn join-item flex-1 md:flex-none"
              :class="worstFirst ? 'btn-primary' : 'bg-base-100'"
              :aria-pressed="worstFirst"
              @click="worstFirst = true"
            >
              Problems first
            </button>
            <button
              type="button"
              class="btn join-item flex-1 md:flex-none"
              :class="worstFirst ? 'bg-base-100' : 'btn-primary'"
              :aria-pressed="!worstFirst"
              @click="worstFirst = false"
            >
              Name A–Z
            </button>
          </div>
        </div>

        <!-- A narrow screen gets one trigger and a sheet, because the states and
             the account's own filters do not fit a row there. From md up the
             chips stay in view, which is faster when there is room for them. -->
        <CatalogueFilter
          v-model="statusFilter"
          v-model:mine="mineOnly"
          v-model:subscribed="subscribedOnly"
          :statuses="statusOptions"
          :mine-count="mineCount"
          :subscribed-count="subscribedCount"
          :show-mine="!!user && (!!mineCount || mineOnly)"
          :show-subscribed="!!user && (!!subscribedCount || subscribedOnly)"
          :result-count="shownCount"
          label="Filter services"
          class="md:hidden"
        />

        <StatusFilter
          v-model="statusFilter"
          :statuses="statusOptions"
          label="Filter services"
          class="hidden md:flex"
          @clear="clearChips"
        >
          <FilterChip
            v-if="user && (mineCount || mineOnly)"
            v-model="mineOnly"
            label="My services"
            :count="mineCount"
          />
          <FilterChip
            v-if="user && (subscribedCount || subscribedOnly)"
            v-model="subscribedOnly"
            label="Subscribed"
            :count="subscribedCount"
          />
        </StatusFilter>
      </div>

      <div v-if="error" role="alert" class="alert alert-error mt-6">
        <span>Could not load the status list. The API may still be warming up.</span>
      </div>

      <div
        v-else-if="!vendors.length"
        class="mt-6 flex items-center justify-center gap-3 py-16 opacity-70"
      >
        <span class="loading loading-spinner" />
        <span>Waiting for the first poll cycle…</span>
      </div>

      <template v-else>
        <div v-if="onlyPinnedMatch" class="empty-state mt-6 rounded-2xl px-6 py-10 text-center">
          <span
            class="mx-auto grid size-11 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
          >
            <AppIcon name="pin" class="size-5" />
          </span>
          <h3 class="mt-3 text-base font-semibold">{{ emptyTitle }}</h3>
          <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
            {{ emptyHint }}
          </p>
          <a href="#pinned-services" class="btn btn-primary btn-sm mt-4">Open the pinned highlight</a>
        </div>

        <div v-else-if="!searched.length" class="mt-6 card border border-base-300 bg-base-100">
          <div class="card-body gap-3">
            <div>
              <h2 class="text-lg font-semibold">No match for “{{ query }}”</h2>
              <p class="mt-1 text-sm opacity-70">
                We do not monitor that service yet. Suggest it and we will take a look.
              </p>
            </div>

            <div v-if="suggestState === 'sent'" role="status" class="alert alert-success">
              <div>
                <p class="font-medium">Thanks, your suggestion was recorded.</p>
                <p class="text-sm opacity-80">
                  A moderator will review it before it starts being monitored.
                </p>
              </div>
            </div>

            <div v-else-if="suggestState === 'exists'" role="status" class="alert alert-warning">
              <div>
                <p class="font-medium">{{ suggestMessage }}</p>
                <NuxtLink :to="suggestLink" class="link text-sm">Open its status page</NuxtLink>
              </div>
            </div>

            <form v-else class="flex flex-col gap-3" @submit.prevent="submitSuggestion">
              <div class="grid gap-3 sm:grid-cols-2">
                <label class="form-control w-full">
                  <span class="label-text mb-1 text-sm">Service name</span>
                  <input
                    v-model="suggestName"
                    type="text"
                    class="input w-full"
                    placeholder="e.g. Some Service"
                    maxlength="80"
                    required
                  />
                </label>
                <label class="form-control w-full">
                  <span class="label-text mb-1 text-sm">Status page URL (optional)</span>
                  <input
                    v-model="suggestUrl"
                    type="url"
                    class="input w-full"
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

        <div v-else-if="!shownCount" class="empty-state mt-6 rounded-2xl px-6 py-10 text-center">
          <span
            class="mx-auto grid size-11 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
          >
            <AppIcon name="filter" class="size-5" />
          </span>
          <h3 class="mt-3 text-base font-semibold">{{ emptyTitle }}</h3>
          <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
            {{ emptyHint }}
          </p>
          <button
            type="button"
            class="btn btn-outline btn-sm mt-4"
            @click="
              statusFilter = [];
              clearChips()
            "
          >
            Clear filters
          </button>
        </div>

        <div v-else class="mt-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
          <NuxtLink
            v-for="vendor in visible"
            :key="vendor.slug"
            :to="vendorLink(vendor)"
            class="service-card card border border-base-300 bg-base-100 shadow-sm"
          >
            <div class="card-body group gap-0 p-4">
              <div class="flex items-start justify-between gap-3">
                <div class="flex min-w-0 items-center gap-2.5">
                  <VendorLogo :src="vendor.logoUrl" :name="vendor.name" :size="36" />
                  <h3 class="text-sm font-semibold leading-snug">
                    {{ nameWithoutRegion(vendor.name) }}
                  </h3>
                  <span
                    v-if="vendor.mark"
                    role="img"
                    :aria-label="vendor.mark.label"
                    :title="vendor.mark.label"
                  >
                    <BellIcon class="size-3.5" :class="vendor.mark.cls" />
                  </span>
                </div>
                <StatusBadge :status="vendor.status" size="sm" class="shrink-0" />
              </div>
              <p class="mt-3 flex flex-wrap items-center gap-1.5 text-xs text-base-content/40">
                <span>
                  {{ vendor.kind === 'monitor' ? 'User monitor' : vendor.category || 'service' }}
                </span>
                <template v-if="regionCode(vendor.name)">
                  <span aria-hidden="true">·</span>
                  <span class="font-mono text-[10px]">{{ regionCode(vendor.name) }}</span>
                </template>
                <span
                  v-if="privateSlugs.has(vendor.slug)"
                  class="badge badge-ghost badge-sm"
                  title="Private: only you can see this one."
                >
                  private
                </span>
              </p>
              <div
                class="mt-4 flex items-center justify-between gap-2 border-t border-base-300/60 pt-3 text-[11px] text-base-content/45"
              >
                <span>
                  <strong class="font-semibold text-base-content/70">{{ vendor.components }}</strong>
                  components
                </span>
                <span
                  class="inline-flex items-center gap-1 font-medium text-base-content/55 group-hover:text-primary"
                >
                  View status
                  <AppIcon name="arrow-up-right" class="size-3" />
                </span>
              </div>
            </div>
          </NuxtLink>
        </div>

        <p v-if="shownCount && shownCount !== boardVendors.length" class="mt-6 text-sm opacity-60">
          Showing {{ shownCount }} of {{ boardVendors.length }} services in the catalogue.
        </p>
      </template>
    </section>

    <!-- Developer API & MCP -->
    <section id="developers" class="mx-auto max-w-7xl px-4 pb-16 sm:px-6 lg:px-8">
      <div class="flex flex-col gap-2">
        <div
          class="flex items-center gap-2 text-[11px] font-bold uppercase tracking-[0.16em] text-primary"
        >
          <span class="h-px w-5 bg-primary/40"></span>For developers
        </div>
        <h2 class="text-2xl font-bold tracking-[-0.03em] sm:text-3xl">Status API &amp; MCP server</h2>
        <p class="max-w-2xl text-sm leading-relaxed text-base-content/55 sm:text-base">
          Free, read-only JSON endpoints and a read-only Model Context Protocol connector with the
          current status of every monitored service. No key, no signup.
        </p>
      </div>

      <div class="mt-6 grid gap-4 lg:grid-cols-2">
        <div class="card border border-base-300 bg-base-100 shadow-sm">
          <div class="card-body gap-0 p-0">
            <div
              class="flex flex-col gap-4 border-b border-base-300/70 p-5 sm:flex-row sm:items-center sm:justify-between sm:p-6"
            >
              <div class="flex items-start gap-3.5">
                <span class="grid size-10 shrink-0 place-items-center rounded-xl bg-primary-soft text-primary">
                  <AppIcon name="code" class="size-5" />
                </span>
                <div>
                  <h3 class="text-base font-bold tracking-tight">Status API</h3>
                  <p class="mt-1 text-sm text-base-content/50">
                    Read-only JSON endpoints for the catalogue, one service and the change feed.
                  </p>
                </div>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <span class="badge badge-soft badge-success badge-sm">No key required</span>
                <NuxtLink to="/api" class="btn btn-outline btn-xs h-7">Full docs</NuxtLink>
              </div>
            </div>

            <div class="space-y-2 p-5 sm:p-6">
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
              <div class="code-block mt-3">
                <div class="code-block-head">
                  <span>Example request</span>
                  <span>bash</span>
                </div>
                <pre><code>curl -s {{ apiBase }}/api/v1/vendors</code></pre>
              </div>
            </div>
          </div>
        </div>

        <div class="card border border-base-300 bg-base-100 shadow-sm">
          <div class="card-body gap-0 p-0">
            <div
              class="flex flex-col gap-4 border-b border-base-300/70 p-5 sm:flex-row sm:items-center sm:justify-between sm:p-6"
            >
              <div class="flex items-start gap-3.5">
                <span class="grid size-10 shrink-0 place-items-center rounded-xl bg-primary-soft text-primary">
                  <AppIcon name="radio" class="size-5" />
                </span>
                <div>
                  <h3 class="text-base font-bold tracking-tight">MCP server</h3>
                  <p class="mt-1 text-sm text-base-content/50">
                    Streamable HTTP for AI assistants. Read-only, stateless, no signup.
                  </p>
                </div>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <span class="badge badge-soft badge-info badge-sm">Read-only</span>
                <NuxtLink to="/api#mcp" class="btn btn-outline btn-xs h-7">MCP docs</NuxtLink>
              </div>
            </div>

            <div class="p-5 sm:p-6">
              <div class="endpoint-row">
                <span class="badge badge-soft badge-primary badge-sm font-mono">POST</span>
                <div>
                  <code class="break-all text-xs font-semibold">{{ mcpEndpoint }}</code>
                  <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                    Stateless Streamable HTTP endpoint; the same read budget as the JSON API
                  </p>
                </div>
              </div>

              <div class="code-block mt-3">
                <div class="code-block-head">
                  <span>Client configuration</span>
                  <span>mcp.json</span>
                </div>
                <pre><code>{{ mcpConfig }}</code></pre>
              </div>

              <div class="mt-3 space-y-2">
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
            </div>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

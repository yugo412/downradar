<script setup lang="ts">
import type {
  ComponentHistory,
  ComponentHistoryDay,
  ComponentStatus,
  ComponentStatusDay,
  GroupDetail,
  Vendor,
  VendorDetail,
} from '~/types/api'

const props = defineProps<{ vendor: VendorDetail; ownerId?: number }>()

const route = useRoute()
const router = useRouter()

const { user, canManageServices } = useAuth()
const isOwner = computed(
  () => props.ownerId != null && props.ownerId === user.value?.id,
)

const isMonitor = computed(() => props.vendor.kind === 'monitor')
const incidents = computed(() => props.vendor.incidents ?? [])
const events = computed(() => props.vendor.recentEvents ?? [])
const openIncidents = computed(() => incidents.value.filter((i) => !i.resolvedAt))

// A status page can report a hundred components, so the table is searchable. The
// list is already here, so the filter runs in the browser: it is instant, and the
// page stays one cached fetch that everybody gets the same copy of.
const search = ref('')
const issuesOnly = ref(false)
const hiddenOnly = ref(false)

function localDateString(date = new Date()): string {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

function isCalendarDate(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false
  const parsed = new Date(`${value}T00:00:00Z`)
  return !Number.isNaN(parsed.getTime()) && parsed.toISOString().slice(0, 10) === value
}

function requestedHistoryDate(raw: unknown): string {
  const value = String(raw ?? '').trim()
  if (!isCalendarDate(value)) return ''
  if (value >= todayDate.value) return ''
  return value
}

// The history date picker. Empty means the live page: the vendor payload's
// current states. A chosen past date swaps the rows for the statuses
// reconstructed from status_events for that day, and lives in the query as
// date=YYYY-MM-DD so a link opens the same historical view.
const todayDate = ref(localDateString())
const historyDate = ref(requestedHistoryDate(route.query.date))
const datePickerOpen = ref(false)
const historyLoading = ref(Boolean(historyDate.value))
const historyDateError = ref('')
const pastComponents = ref<ComponentStatus[] | null>(null)

const viewingPast = computed(
  () => Boolean(historyDate.value) && historyDate.value < todayDate.value,
)
const selectedDateLabel = computed(() => {
  if (!historyDate.value) return ''
  const parsed = new Date(`${historyDate.value}T00:00:00`)
  if (Number.isNaN(parsed.getTime())) return historyDate.value
  return parsed.toLocaleDateString('en-GB', {
    day: 'numeric',
    month: 'long',
    year: 'numeric',
  })
})

const needle = computed(() => search.value.trim().toLowerCase())
const matched = computed(() => {
  if (!needle.value) return components.value
  return components.value.filter(
    (c) =>
      c.name.toLowerCase().includes(needle.value) ||
      (c.group ?? '').toLowerCase().includes(needle.value) ||
      (isOwner.value && (c.url ?? '').toLowerCase().includes(needle.value)),
  )
})

function isIssue(component: ComponentStatus): boolean {
  return component.status !== 'ok' && component.status !== 'maintenance'
}

const hiddenCount = computed(() => matched.value.filter((c) => c.hidden).length)

const filteredComponents = computed(() => {
  let list = matched.value
  if (issuesOnly.value) list = list.filter(isIssue)
  if (canManageServices.value && hiddenOnly.value) {
    list = list.filter((c) => c.hidden)
  }
  return list
})

const shownComponents = computed(() => filteredComponents.value)

const filteringComponents = computed(
  () =>
    Boolean(needle.value) ||
    issuesOnly.value ||
    (canManageServices.value && hiddenOnly.value),
)

function clearComponentFilters() {
  search.value = ''
  issuesOnly.value = false
  hiddenOnly.value = false
}

// The parts of the page are tabs rather than one long scroll, and the open tab
// is part of the address. The public tabs can be read from the query on the
// server; the log is staff and owner only, so it joins after the session is
// known and is never part of the cached page.
type PublicTab = 'components' | 'incidents' | 'recent'
type Tab = PublicTab | 'logs'

const publicTabs = computed<{ value: PublicTab; label: string }[]>(() => {
  const tabs: { value: PublicTab; label: string }[] = [
    { value: 'components', label: 'Components' },
  ]
  if (!isMonitor.value) tabs.push({ value: 'incidents', label: 'Incidents' })
  tabs.push({ value: 'recent', label: 'Recent status' })
  return tabs
})

function isPublicTab(value: string): value is PublicTab {
  return publicTabs.value.some((tab) => tab.value === value)
}

function requestedTab(): Tab {
  const wanted = String(route.query.tab ?? '')
  return isPublicTab(wanted) ? wanted : 'components'
}

const tab = ref<Tab>(requestedTab())

// Group headers toggle their rows. Every group starts open; the state is kept
// by group key and only applied when the group has matching rows, so a filter
// that yields rows for a previously collapsed group still shows them.
const collapsedGroups = ref<Record<string, boolean>>({})


function selectTab(next: Tab) {
  tab.value = next
  const query = { ...route.query }
  if (next === 'components') {
    delete query.tab
  } else {
    query.tab = next
  }
  router.replace({ query })
}

// Staff manage what the public page shows from this same list. The public read
// never carries a hidden component, so staff need the list that includes them;
// it is fetched in the browser so the cached page stays the same for everyone.
const adminComponents = ref<ComponentStatus[] | null>(null)
const liveComponents = computed(() =>
  canManageServices.value && adminComponents.value
    ? adminComponents.value
    : props.vendor.componentsList ?? [],
)
const components = computed(() => {
  if (viewingPast.value) return pastComponents.value ?? []
  return liveComponents.value
})

// The sidebar repeats the group the header names, so it reads the group once and
// only when the service belongs to one. A failed read leaves the sidebar out
// rather than failing the page it decorates.
const groupSlug = computed(() => props.vendor.group?.slug ?? '')
const { data: group } = useAsyncData<GroupDetail | null>(
  () => `service-group:${groupSlug.value || 'none'}`,
  async () => {
    if (!groupSlug.value) return null
    try {
      const res = await $fetch<{ group: GroupDetail }>(
        `/api/v1/groups/${encodeURIComponent(groupSlug.value)}`,
      )
      return res.group ?? null
    } catch {
      return null
    }
  },
)

type SidebarRow = { service: Vendor; current: boolean }

const sidebarRows = computed<SidebarRow[]>(() => {
  const detail = group.value
  if (!detail || !detail.services.length) return []
  const others = detail.services
    .filter((service) => service.slug !== props.vendor.slug)
    .slice(0, 4)
  return [
    { service: props.vendor as Vendor, current: true },
    ...others.map((service) => ({ service, current: false })),
  ]
})

function sidebarName(service: Vendor): string {
  const short = nameWithoutRegion(service.name).replace(/[\s\-–—]+$/, '')
  return short || service.name
}

function sidebarMeta(row: SidebarRow): string {
  const service = row.service
  const meta =
    regionCode(service.name) ||
    service.category ||
    (service.kind === 'monitor' ? 'User monitor' : 'Service')
  return row.current ? `${meta} · viewing` : meta
}

const pollMinutes = computed(() =>
  Math.max(1, Math.round((props.vendor.pollIntervalSeconds ?? 900) / 60)),
)

const infoNote = computed(() => {
  const history = 'Component history covers the last 60 days; no private telemetry is collected.'
  if (isMonitor.value) {
    const paused = props.vendor.paused ? ' Checks are currently paused.' : ''
    return `DownRadar runs this monitor's HTTP checks every ${pollMinutes.value} min by default; the interval can be changed per service or profile.${paused} ${history}`
  }
  const paused = props.vendor.paused ? ' Polling is currently paused.' : ''
  return `DownRadar reads the public status page every ${pollMinutes.value} min by default (5 minutes while an incident is open); the interval can be changed per service or profile.${paused} ${history}`
})

// The component list with the hidden rows included is a staff read. It is asked
// for in the browser, so the cached page never carries it, and it replaces the
// public list for staff once it arrives.
async function loadAdminComponents() {
  if (!canManageServices.value) {
    adminComponents.value = null
    return
  }
  try {
    const answer = await $fetch<{ components: ComponentStatus[] }>(
      `/api/v1/services/${props.vendor.slug}/components`,
    )
    adminComponents.value = answer.components
  } catch {
    adminComponents.value = null
  }
}

onMounted(loadAdminComponents)

watch(canManageServices, (allowed) => {
  if (allowed) {
    void loadAdminComponents()
  } else {
    adminComponents.value = null
    hiddenOnly.value = false
  }
})

const currentOffset = () => -new Date().getTimezoneOffset()

let pastRequest = 0

async function loadPastComponents() {
  const request = ++pastRequest
  const date = historyDate.value
  if (!date) {
    pastComponents.value = null
    historyDateError.value = ''
    historyLoading.value = false
    return
  }
  historyLoading.value = true
  historyDateError.value = ''
  try {
    const answer = await $fetch<ComponentStatusDay>(
      `/api/v1/vendors/${encodeURIComponent(props.vendor.slug)}/component-statuses`,
      { query: { date, offset: currentOffset() } },
    )
    if (request !== pastRequest) return
    pastComponents.value = answer.components
  } catch (err) {
    if (request !== pastRequest) return
    pastComponents.value = null
    historyDateError.value = apiError(err, 'Could not read the component statuses for that date.')
  } finally {
    if (request === pastRequest) historyLoading.value = false
  }
}

// A component's 60-day bar is read only when its row is opened, so a vendor
// with hundreds of components does not carry every bar in its page payload.
const openHistory = ref<string | null>(null)
const historyByComponent = ref<Record<string, ComponentHistory>>({})
const historyBusy = ref('')
const historyError = ref('')

function loadedHistory(sourceId: string): ComponentHistory | null {
  return historyByComponent.value[sourceId] ?? null
}

// Same colours as the state badges, with the unknown state kept grey as its
// badge is, and a day with no recorded state faded out.
const HISTORY_BAR_CLASS: Record<string, string> = {
  ok: 'u-ok',
  maintenance: 'u-maint',
  degraded: 'u-warn',
  partial: 'u-warn',
  major: 'u-bad',
  unknown: 'u-none',
  '': 'u-none',
}

function historyBarClass(status: string): string {
  return HISTORY_BAR_CLASS[status] ?? 'u-none'
}

function statusDot(status: string): string {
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

function dayLabel(day: string): string {
  const parsed = new Date(`${day}T00:00:00Z`)
  if (Number.isNaN(parsed.getTime())) return day
  return parsed.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' })
}

function dayTooltip(day: ComponentHistoryDay): string {
  return `${dayLabel(day.date)} · ${day.status ? statusMeta(day.status).label : 'No data'}`
}

function historyAria(name: string, history: ComponentHistory | null): string {
  if (!history) return `Status history of ${name}`
  const days = history.days
  if (!days.length) return `Status history of ${name}`
  const first = days[0]!.date
  const last = days[days.length - 1]!.date
  return `Status history of ${name} from ${dayLabel(first)} to ${dayLabel(last)}`
}

// The open history bar is part of the view, so its window follows the chosen
// date: a past date ends the sixty-day bar on that day.
let historyReload = 0

async function reloadOpenHistory() {
  const sourceId = openHistory.value
  if (!sourceId) return
  const request = ++historyReload
  delete historyByComponent.value[sourceId]
  historyError.value = ''
  historyBusy.value = sourceId
  try {
    const query: Record<string, string | number> = {
      sourceId,
      offset: currentOffset(),
    }
    if (viewingPast.value) query.end = historyDate.value
    const answer = await $fetch<ComponentHistory>(
      `/api/v1/vendors/${encodeURIComponent(props.vendor.slug)}/component-history`,
      { query },
    )
    if (request !== historyReload) return
    historyByComponent.value = {
      ...historyByComponent.value,
      [sourceId]: answer,
    }
  } catch (err) {
    if (request !== historyReload) return
    historyError.value = apiError(err, 'Could not read the component history.')
  } finally {
    if (request === historyReload) historyBusy.value = ''
  }
}

function syncDateQuery(date: string) {
  const current = String(route.query.date ?? '').trim()
  if (date === current) return
  const query = { ...route.query }
  if (date) query.date = date
  else delete query.date
  router.replace({ query })
}

async function applyDate(date: string) {
  historyDate.value = date
  pastComponents.value = null
  historyDateError.value = ''
  pastRequest++
  if (viewingPast.value) {
    await loadPastComponents()
  } else {
    historyLoading.value = false
  }
  await reloadOpenHistory()
}

async function selectDate(date: string) {
  const valid = requestedHistoryDate(date)
  datePickerOpen.value = false
  if (valid === historyDate.value) {
    syncDateQuery(valid)
    return
  }
  syncDateQuery(valid)
  await applyDate(valid)
}

async function onDateChosen(event: Event) {
  const value = (event.target as HTMLInputElement).value
  await selectDate(value)
}

async function returnToToday() {
  datePickerOpen.value = false
  await selectDate('')
}

watch(
  () => route.query.date,
  async (value) => {
    const raw = String(value ?? '').trim()
    const valid = requestedHistoryDate(raw)
    if (raw && !valid) syncDateQuery('')
    if (valid === historyDate.value) return
    datePickerOpen.value = false
    await applyDate(valid)
  },
)

watch(
  () => props.vendor.slug,
  () => {
    openHistory.value = null
    historyByComponent.value = {}
    historyError.value = ''
    historyBusy.value = ''
    // A different service starts live unless its own URL carries a valid date.
    const nextDate = requestedHistoryDate(route.query.date)
    historyDate.value = nextDate
    pastComponents.value = null
    historyDateError.value = ''
    historyLoading.value = Boolean(nextDate)
    datePickerOpen.value = false
    collapsedGroups.value = {}
    if (isMonitor.value && tab.value === 'incidents') {
      selectTab('components')
    }
    void loadAdminComponents()
    if (nextDate) void loadPastComponents()
  },
)

onMounted(() => {
  const clientToday = localDateString()
  if (todayDate.value !== clientToday) {
    todayDate.value = clientToday
  }
  const raw = String(route.query.date ?? '').trim()
  const initial = requestedHistoryDate(raw)
  if (raw && !initial) syncDateQuery('')
  if (initial !== historyDate.value) {
    historyDate.value = initial
    if (initial) void loadPastComponents()
  } else if (viewingPast.value) {
    void loadPastComponents()
  } else if (historyDate.value) {
    historyDate.value = ''
    historyLoading.value = false
    syncDateQuery('')
  }
})

const hideBusy = ref('')
const hideError = ref('')

// Hiding a component only changes what the public page shows. The row keeps its
// state and keeps being polled, so showing it again restores the history.
async function setComponentHidden(component: ComponentStatus, hidden: boolean) {
  hideBusy.value = component.sourceId
  hideError.value = ''
  try {
    await $fetch(`/api/v1/services/${props.vendor.slug}/components`, {
      method: 'PATCH',
      body: { sourceId: component.sourceId, hidden },
    })
    if (viewingPast.value) {
      await loadPastComponents()
    } else {
      await loadAdminComponents()
    }
  } catch (err) {
    hideError.value = apiError(err, 'Could not change what the page shows.')
  } finally {
    hideBusy.value = ''
  }
}

async function toggleHistory(component: ComponentStatus) {
  if (openHistory.value === component.sourceId) {
    openHistory.value = null
    return
  }

  openHistory.value = component.sourceId
  historyError.value = ''
  if (historyByComponent.value[component.sourceId]) return

  historyBusy.value = component.sourceId
  try {
    // The day boundary is the reader's, not the server's: the offset is the
    // browser's distance from UTC in minutes east of it. A past view ends the
    // sixty-day bar on the selected date.
    const query: Record<string, string | number> = {
      sourceId: component.sourceId,
      offset: currentOffset(),
    }
    if (viewingPast.value) query.end = historyDate.value
    const answer = await $fetch<ComponentHistory>(
      `/api/v1/vendors/${encodeURIComponent(props.vendor.slug)}/component-history`,
      { query },
    )
    historyByComponent.value = {
      ...historyByComponent.value,
      [component.sourceId]: answer,
    }
  } catch (err) {
    historyError.value = apiError(err, 'Could not read the component history.')
  } finally {
    historyBusy.value = ''
  }
}

const showLogs = computed(
  () => canManageServices.value || (props.ownerId != null && props.ownerId === user.value?.id),
)

function syncTabFromQuery() {
  const wanted = String(route.query.tab ?? '')
  if (wanted === 'logs') {
    tab.value = showLogs.value ? 'logs' : 'components'
    return
  }
  tab.value = isPublicTab(wanted) ? wanted : 'components'
}

watch(() => route.query.tab, syncTabFromQuery)

watch(showLogs, (allowed) => {
  if (!allowed && tab.value === 'logs') {
    selectTab('components')
  } else if (allowed && String(route.query.tab ?? '') === 'logs') {
    tab.value = 'logs'
  }
})

onMounted(() => {
  if (showLogs.value && String(route.query.tab ?? '') === 'logs') {
    tab.value = 'logs'
  }
})

type ComponentGroup = {
  key: string
  name: string
  components: ComponentStatus[]
  worst: string
}

function groupKey(component: ComponentStatus): string {
  const name = (component.group ?? '').trim()
  return name ? `group:${name}` : 'ungrouped'
}

function groupPanelId(key: string): string {
  return `component-section-${key.replace(/[^a-z0-9]+/gi, '-')}`
}

function groupIsOpen(key: string): boolean {
  if (filteringComponents.value) return true
  return !collapsedGroups.value[key]
}

function toggleGroup(key: string) {
  if (filteringComponents.value) return
  collapsedGroups.value = {
    ...collapsedGroups.value,
    [key]: !collapsedGroups.value[key],
  }
}

function groupBreakdown(section: ComponentGroup): string {
  const total = section.components.length
  const counts = new Map<string, number>()
  for (const component of section.components) {
    if (component.status === 'ok') continue
    counts.set(component.status, (counts.get(component.status) ?? 0) + 1)
  }
  const parts = [...counts].map(
    ([status, count]) => `${count} ${statusMeta(status).label.toLowerCase()}`,
  )
  const noun = total === 1 ? 'component' : 'components'
  return parts.length ? `${total} ${noun} · ${parts.join(' · ')}` : `${total} ${noun} · all operational`
}

function groupIcon(name: string): string {
  const value = name.toLowerCase()
  if (/comput|ec2|server|container|function|kubernetes|lambda|vm|instance|worker/.test(value)) {
    return 'server'
  }
  if (/stor|block|object|file|backup|disk|bucket/.test(value)) return 'layers'
  if (/data|sql|db|cache|warehouse|search|analytic/.test(value)) return 'database'
  if (/net|dns|vpc|cdn|route|gateway|load|deliver|traffic/.test(value)) return 'network'
  if (/sec|iam|auth|key|guard|ident|access/.test(value)) return 'shield'
  if (/mgmt|management|monitor|observ|log|metric|billing|account/.test(value)) return 'sliders'
  return 'server'
}

// A vendor that reports component groups gets a heading row per group, in the
// order the API sent them. Rows stay in the provider's order within each group,
// and a vendor with no groups keeps one unheaded flat list.
const shownGroups = computed<ComponentGroup[]>(() => {
  const hasGroups = filteredComponents.value.some((c) => (c.group ?? '').trim() !== '')
  if (!hasGroups) {
    const worst = worstStatus(filteredComponents.value)
    return [{ key: 'ungrouped', name: '', components: shownComponents.value, worst }]
  }

  const sections = new Map<string, ComponentGroup>()
  for (const component of shownComponents.value) {
    const key = groupKey(component)
    let section = sections.get(key)
    if (!section) {
      section = {
        key,
        name: key === 'ungrouped' ? '' : (component.group ?? '').trim(),
        components: [],
        worst: 'ok',
      }
      sections.set(key, section)
    }
    section.components.push(component)
  }

  const ordered: ComponentGroup[] = []
  const seen = new Set<string>()
  for (const component of components.value) {
    const key = groupKey(component)
    const section = sections.get(key)
    if (!section || seen.has(key)) continue
    seen.add(key)
    section.worst = worstStatus(section.components)
    ordered.push(section)
  }
  for (const [key, section] of sections) {
    if (!seen.has(key)) {
      section.worst = worstStatus(section.components)
      ordered.push(section)
    }
  }

  return ordered
})

function worstStatus(list: ComponentStatus[]): string {
  let worst = 'ok'
  for (const component of list) {
    if (severity(component.status) > severity(worst)) worst = component.status
  }
  return worst
}

const filterSummary = computed(() => {
  if (filteringComponents.value) {
    return `${shownComponents.value.length} of ${components.value.length} components`
  }
  const groupsShown = shownGroups.value.filter((section) => section.name).length
  if (!groupsShown) return `${components.value.length} components`
  return `${components.value.length} components across ${groupsShown} ${
    groupsShown === 1 ? 'category' : 'categories'
  }`
})

function eventTone(status: string): string {
  switch (status) {
    case 'ok':
      return 'bg-success-soft text-success'
    case 'maintenance':
      return 'bg-base-200 text-info'
    case 'degraded':
    case 'partial':
      return 'bg-warn-soft text-warn-strong'
    case 'major':
      return 'bg-error/15 text-error'
    default:
      return 'bg-base-200 text-base-content/50'
  }
}

function eventIcon(status: string): string {
  if (status === 'ok') return 'circle-check'
  if (status === 'maintenance') return 'clock'
  if (status === 'degraded' || status === 'partial' || status === 'major') {
    return 'alert-triangle'
  }
  return 'info'
}
</script>

<template>
  <div
    class="mt-8 grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_320px] xl:grid-cols-[minmax(0,1fr)_336px]"
  >
    <div class="min-w-0 space-y-6">
      <section
        v-if="vendor.generatedSummary?.text"
        class="rounded-2xl border border-primary/20 border-l-4 border-l-primary bg-base-100 p-5 shadow-sm"
      >
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="flex items-center gap-3">
            <span
              class="grid size-8 shrink-0 place-items-center rounded-lg bg-primary-soft text-primary"
            >
              <AppIcon name="activity" class="size-4" />
            </span>
            <div>
              <h2 class="text-sm font-bold tracking-tight">Generated summary</h2>
              <p class="text-xs text-base-content/45">Written from the official status data</p>
            </div>
          </div>
          <span class="text-xs text-base-content/40">
            Generated <LocalTime :at="vendor.generatedSummary.generatedAt" />
          </span>
        </div>
        <p class="mt-4 text-[15px] leading-7 text-base-content/85">
          {{ vendor.generatedSummary.text }}
        </p>
      </section>

      <div class="card min-w-0 overflow-hidden border border-base-300 bg-base-100 shadow-sm">
        <nav
          class="tabs tabs-bordered detail-tabs overflow-x-auto px-3 sm:px-5"
          role="tablist"
          aria-label="Service details"
        >
          <button
            v-for="t in publicTabs"
            :key="t.value"
            type="button"
            role="tab"
            class="tab gap-2"
            :class="tab === t.value ? 'tab-active' : ''"
            :aria-selected="tab === t.value"
            @click="selectTab(t.value)"
          >
            {{ t.label }}
            <span v-if="t.value === 'components'" class="tab-count-badge">
              {{ components.length }}
            </span>
            <span
              v-else-if="t.value === 'incidents'"
              class="tab-count-badge"
              :class="{ 'is-alert': openIncidents.length > 0 }"
            >
              {{ incidents.length }}
            </span>
          </button>
          <ClientOnly>
            <button
              v-if="showLogs"
              type="button"
              role="tab"
              class="tab gap-2"
              :class="tab === 'logs' ? 'tab-active' : ''"
              :aria-selected="tab === 'logs'"
              @click="selectTab('logs')"
            >
              Logs
            </button>
          </ClientOnly>
        </nav>

        <!-- Components -->
        <div v-if="tab === 'components'" role="tabpanel">
          <div
            v-if="components.length"
            class="border-b border-base-300/70 px-4 py-4 sm:px-5"
          >
            <div class="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
              <div class="flex w-full items-center gap-2 lg:max-w-sm">
                <div class="relative w-full">
                  <span
                    class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-base-content/35"
                  >
                    <AppIcon name="search" class="size-4" />
                  </span>
                  <input
                    v-model="search"
                    type="search"
                    class="input h-10 w-full pl-9 text-sm"
                    :placeholder="`Search ${components.length} components…`"
                    aria-label="Search components"
                    autocomplete="off"
                  />
                </div>
                <div class="relative" @keydown.esc="datePickerOpen = false">
                  <button
                    type="button"
                    class="btn btn-outline btn-sm btn-square h-10 w-10 border-base-300 bg-base-100"
                    :class="viewingPast ? 'btn-active' : ''"
                    :aria-label="
                      viewingPast
                        ? `Viewing ${selectedDateLabel}. Change the date`
                        : 'View component statuses on a past date'
                    "
                    :aria-expanded="datePickerOpen"
                    aria-haspopup="dialog"
                    aria-controls="component-date-picker"
                    @click="datePickerOpen = !datePickerOpen"
                  >
                    <AppIcon name="calendar" class="size-4" />
                  </button>
                  <div
                    v-if="datePickerOpen"
                    id="component-date-picker"
                    role="dialog"
                    aria-label="Choose a date to view component statuses"
                    class="absolute right-0 z-20 mt-2 w-56 max-w-[calc(100vw-2rem)] rounded-xl border border-base-300 bg-base-100 p-3 shadow-lg sm:w-64"
                  >
                    <label class="flex flex-col gap-1 text-xs font-medium text-base-content/70">
                      View statuses on
                      <input
                        type="date"
                        class="input mt-1 w-full text-sm font-normal"
                        :value="historyDate || todayDate"
                        :max="todayDate"
                        aria-label="Choose a past date"
                        @change="onDateChosen"
                      />
                    </label>
                    <div class="mt-3 flex items-center justify-between gap-2">
                      <button
                        v-if="viewingPast"
                        type="button"
                        class="link link-hover link-primary text-xs font-semibold"
                        @click="returnToToday()"
                      >
                        Back to today
                      </button>
                      <span v-else class="text-xs text-base-content/45">Showing live statuses</span>
                      <button
                        type="button"
                        class="link link-hover text-xs font-semibold text-base-content/50"
                        @click="datePickerOpen = false"
                      >
                        Close
                      </button>
                    </div>
                  </div>
                </div>
              </div>

              <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
                <label class="flex cursor-pointer items-center gap-2 text-sm text-base-content/65">
                  <input
                    v-model="issuesOnly"
                    type="checkbox"
                    class="checkbox checkbox-sm checkbox-primary"
                  />
                  <span>Issues only</span>
                </label>
                <label
                  v-if="canManageServices && (hiddenCount || hiddenOnly)"
                  class="flex cursor-pointer items-center gap-2 text-sm text-base-content/65"
                >
                  <input
                    v-model="hiddenOnly"
                    type="checkbox"
                    class="checkbox checkbox-sm checkbox-primary"
                  />
                  <span>Hidden only</span>
                </label>
                <span class="hidden h-4 w-px bg-base-300 sm:block" />
                <span class="text-xs font-medium text-base-content/40" aria-live="polite">
                  {{ filterSummary }}
                </span>
                <button
                  v-if="filteringComponents"
                  type="button"
                  class="link link-hover link-primary text-xs font-semibold"
                  @click="clearComponentFilters"
                >
                  Clear
                </button>
              </div>
            </div>
          </div>

          <div
            v-if="viewingPast"
            role="status"
            class="flex flex-wrap items-center justify-between gap-2 border-b border-base-300/70 bg-base-200/40 px-4 py-2.5 text-sm sm:px-5"
          >
            <span>
              Viewing <strong>{{ selectedDateLabel }}</strong>
            </span>
            <button
              type="button"
              class="link link-hover link-primary text-xs font-semibold"
              @click="returnToToday()"
            >
              Back to today
            </button>
          </div>
          <p v-if="historyDateError" role="alert" class="px-4 pt-3 text-sm text-error sm:px-5">
            {{ historyDateError }}
          </p>
          <p v-if="hideError" role="alert" class="px-4 pt-3 text-sm text-error sm:px-5">
            {{ hideError }}
          </p>

          <div v-if="historyLoading" class="flex justify-center py-10">
            <span class="loading loading-spinner loading-sm" />
          </div>
          <div
            v-else-if="!components.length"
            class="empty-state m-4 rounded-xl px-6 py-10 text-center text-sm text-base-content/50"
          >
            <template v-if="viewingPast">No components were reported on this date.</template>
            <template v-else>No components reported yet.</template>
          </div>
          <div
            v-else-if="!shownComponents.length"
            class="empty-state m-4 rounded-xl px-6 py-10 text-center"
          >
            <p class="text-sm font-medium">
              <template v-if="needle">No component matches “{{ search.trim() }}”.</template>
              <template v-else-if="hiddenOnly">No hidden components match your filters.</template>
              <template v-else>No component has an open issue.</template>
            </p>
            <p class="mt-1 text-xs leading-relaxed text-base-content/45">
              Try another component name, or clear the search and issues filter.
            </p>
            <button
              type="button"
              class="btn btn-outline btn-sm mt-4 border-base-300 bg-base-100"
              @click="clearComponentFilters"
            >
              Clear filters
            </button>
          </div>

          <template v-else>
            <section
              v-for="(section, sectionIndex) in shownGroups"
              :key="section.key"
              class="component-group"
              :class="{ 'border-t border-base-300/70': sectionIndex > 0 }"
              :aria-labelledby="section.name ? `group-${section.key}-title` : undefined"
            >
              <div
                v-if="section.name"
                class="flex items-center justify-between gap-3 px-4 py-3.5 sm:px-5"
              >
                <button
                  type="button"
                  class="flex min-w-0 items-center gap-3 text-left"
                  :class="{ 'cursor-default': filteringComponents }"
                  :aria-expanded="groupIsOpen(section.key)"
                  :aria-controls="groupPanelId(section.key)"
                  @click="toggleGroup(section.key)"
                >
                  <span
                    class="grid size-8 shrink-0 place-items-center rounded-lg"
                    :class="
                      severity(section.worst) > 2
                        ? 'bg-warn-soft text-warn-strong'
                        : 'bg-base-200 text-base-content/55'
                    "
                  >
                    <AppIcon :name="groupIcon(section.name)" class="size-4" />
                  </span>
                  <span class="min-w-0">
                    <span
                      :id="`group-${section.key}-title`"
                      class="block text-sm font-bold tracking-tight"
                    >
                      {{ section.name }}
                    </span>
                    <span class="mt-0.5 block text-[11px] text-base-content/40">
                      {{ groupBreakdown(section) }}
                    </span>
                  </span>
                  <AppIcon
                    name="chevron-down"
                    class="size-3.5 shrink-0 text-base-content/35 transition-transform"
                    :class="{ 'rotate-180': !groupIsOpen(section.key) }"
                  />
                </button>
                <div class="shrink-0">
                  <StatusBadge
                    v-if="severity(section.worst) > 0"
                    :status="section.worst"
                    size="sm"
                  />
                  <span
                    v-else
                    class="hidden items-center gap-1.5 text-xs font-semibold text-success sm:inline-flex"
                  >
                    <AppIcon name="circle-check" class="size-4" />All operational
                  </span>
                </div>
              </div>

              <div
                v-if="!section.name || groupIsOpen(section.key)"
                :id="groupPanelId(section.key)"
                class="overflow-x-auto"
              >
                <table class="components-table">
                  <thead>
                    <tr>
                      <th scope="col">Component</th>
                      <th scope="col">State</th>
                      <th scope="col" class="hidden sm:table-cell">Since</th>
                      <th scope="col" class="hidden md:table-cell">60-day history</th>
                    </tr>
                  </thead>
                  <tbody>
                    <template v-for="c in section.components" :key="c.sourceId">
                      <tr class="component-row">
                        <td>
                          <div class="flex items-center gap-2.5">
                            <span
                              class="size-2 shrink-0 rounded-full"
                              :class="statusDot(c.status)"
                            />
                            <div class="min-w-0">
                              <button
                                type="button"
                                class="text-left font-medium text-base-content hover:text-primary"
                                :aria-expanded="openHistory === c.sourceId"
                                :aria-controls="`component-history-${c.sourceId}`"
                                @click="toggleHistory(c)"
                              >
                                {{ c.name }}
                              </button>
                              <span v-if="c.hidden" class="badge badge-ghost badge-xs ml-1">
                                Hidden
                              </span>
                              <div
                                v-if="c.url && isOwner"
                                class="mt-0.5 font-mono text-[11px] break-all text-base-content/45"
                              >
                                {{ c.url }}
                                <span class="badge badge-ghost badge-xs">
                                  Visible only to you
                                </span>
                              </div>
                            </div>
                          </div>
                        </td>
                        <td>
                          <StatusBadge :status="c.status" size="sm" />
                        </td>
                        <td class="hidden text-xs whitespace-nowrap text-base-content/45 sm:table-cell">
                          <LiveAgo v-if="c.changedAt" :at="c.changedAt" />
                          <template v-else>—</template>
                        </td>
                        <td class="hidden md:table-cell">
                          <button
                            type="button"
                            class="inline-flex items-center gap-1.5 text-xs font-medium text-base-content/55 hover:text-primary"
                            :aria-expanded="openHistory === c.sourceId"
                            :aria-controls="`component-history-${c.sourceId}`"
                            :aria-label="`View 60-day history for ${c.name}`"
                            @click="toggleHistory(c)"
                          >
                            <span
                              v-if="historyBusy === c.sourceId"
                              class="loading loading-spinner loading-xs"
                            />
                            <span
                              v-else-if="loadedHistory(c.sourceId)"
                              class="uptime-bar uptime-mini"
                              role="img"
                              :aria-label="historyAria(c.name, loadedHistory(c.sourceId))"
                            >
                              <span
                                v-for="day in loadedHistory(c.sourceId)?.days ?? []"
                                :key="day.date"
                                :class="historyBarClass(day.status)"
                                :title="dayTooltip(day)"
                              />
                            </span>
                            <template v-else>
                              <AppIcon name="bar-chart" class="size-3.5" />
                              <span>60 days</span>
                            </template>
                            <AppIcon
                              name="chevron-down"
                              class="size-3 transition-transform"
                              :class="{ 'rotate-180': openHistory === c.sourceId }"
                            />
                          </button>
                        </td>
                      </tr>
                      <tr v-if="openHistory === c.sourceId" :id="`component-history-${c.sourceId}`">
                        <td colspan="2" class="bg-base-200/30 sm:hidden">
                          <ComponentHistoryPanel
                            :component="c"
                            :history="loadedHistory(c.sourceId)"
                            :busy="historyBusy === c.sourceId"
                            :error="historyError"
                            :end-label="viewingPast ? dayLabel(historyDate) : 'Today'"
                            :can-manage="canManageServices"
                            :hide-busy="hideBusy === c.sourceId"
                            @toggle-hidden="setComponentHidden(c, $event)"
                          />
                        </td>
                        <td colspan="3" class="hidden bg-base-200/30 sm:table-cell md:hidden">
                          <ComponentHistoryPanel
                            :component="c"
                            :history="loadedHistory(c.sourceId)"
                            :busy="historyBusy === c.sourceId"
                            :error="historyError"
                            :end-label="viewingPast ? dayLabel(historyDate) : 'Today'"
                            :can-manage="canManageServices"
                            :hide-busy="hideBusy === c.sourceId"
                            @toggle-hidden="setComponentHidden(c, $event)"
                          />
                        </td>
                        <td colspan="4" class="hidden bg-base-200/30 md:table-cell">
                          <ComponentHistoryPanel
                            :component="c"
                            :history="loadedHistory(c.sourceId)"
                            :busy="historyBusy === c.sourceId"
                            :error="historyError"
                            :end-label="viewingPast ? dayLabel(historyDate) : 'Today'"
                            :can-manage="canManageServices"
                            :hide-busy="hideBusy === c.sourceId"
                            @toggle-hidden="setComponentHidden(c, $event)"
                          />
                        </td>
                      </tr>
                    </template>
                  </tbody>
                </table>
              </div>
            </section>
          </template>
        </div>

        <!-- Incidents -->
        <div
          v-else-if="!isMonitor && tab === 'incidents'"
          role="tabpanel"
          class="p-4 sm:p-5"
        >
          <ul
            v-if="incidents.length"
            class="timeline timeline-vertical timeline-compact incident-timeline mt-2"
          >
            <li v-for="(i, idx) in incidents" :key="i.sourceId">
              <hr v-if="idx > 0" class="bg-base-300" />
              <div class="timeline-middle">
                <span
                  class="grid size-8 place-items-center rounded-full border-2 shadow-sm"
                  :class="
                    i.resolvedAt
                      ? 'border-success bg-success-soft text-success'
                      : 'border-warning bg-warn-soft text-warn-strong'
                  "
                >
                  <AppIcon :name="i.resolvedAt ? 'check' : 'alert-triangle'" class="size-4" />
                </span>
              </div>
              <div class="timeline-end">
                <div class="incident-update-box" :class="{ 'is-latest': !i.resolvedAt }">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <span
                      class="badge badge-soft badge-status"
                      :class="i.resolvedAt ? 'badge-success' : 'badge-warning'"
                    >
                      <span class="badge-dot" />
                      {{ i.resolvedAt ? 'Resolved' : i.status }}
                    </span>
                    <time
                      v-if="i.startedAt"
                      class="font-mono text-[10px] text-base-content/35"
                      :datetime="i.startedAt"
                    >
                      <LocalTime :at="i.startedAt" />
                    </time>
                  </div>
                  <h3 class="mt-2 text-sm leading-snug font-bold text-base-content sm:text-base">
                    {{ i.name }}
                  </h3>
                  <p
                    class="mt-1.5 flex flex-wrap items-baseline gap-x-1.5 text-xs leading-relaxed text-base-content/50"
                  >
                    <template v-if="i.startedAt">
                      <span>Started <LiveAgo :at="i.startedAt" long /></span>
                      <span>·</span>
                    </template>
                    <template v-if="i.resolvedAt">
                      <span>Resolved <LiveAgo :at="i.resolvedAt" long /></span>
                    </template>
                    <span v-else>Ongoing</span>
                    <template v-if="i.impact">
                      <span>·</span>
                      <span>Impact: {{ i.impact }}</span>
                    </template>
                  </p>
                  <a
                    v-if="i.url"
                    :href="i.url"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="mt-2 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
                  >
                    Official notice <AppIcon name="external" class="size-3" />
                  </a>
                </div>
              </div>
              <hr v-if="idx < incidents.length - 1" class="bg-base-300" />
            </li>
          </ul>
          <div v-else class="empty-state rounded-xl px-6 py-10 text-center">
            <p class="text-sm font-medium">No incidents reported.</p>
            <p class="mt-1 text-xs text-base-content/45">
              Nothing has been posted for this service recently.
            </p>
          </div>
        </div>

        <!-- Recent status -->
        <div v-else-if="tab === 'recent'" role="tabpanel" class="p-4 sm:p-5">
          <div class="rounded-xl border border-base-300/70 bg-base-200/35 p-4">
            <p class="text-sm font-semibold">Current state and recorded changes</p>
            <p class="mt-1 text-xs leading-relaxed text-base-content/50">
              DownRadar records each component's current state and its status-change events.
              Aggregate uptime percentages and latency are not collected; a component's 60-day
              history is read from its own recorded states in the Components tab.
            </p>
          </div>
          <div class="mt-4 rounded-xl border border-base-300/70 p-4">
            <div class="flex items-center justify-between gap-3">
              <h3 class="text-sm font-semibold">Status changes</h3>
              <span class="text-[10px] text-base-content/35">
                {{ events.length }} recorded
              </span>
            </div>
            <ul
              v-if="events.length"
              class="timeline timeline-vertical timeline-compact incident-timeline mt-4"
            >
              <li v-for="(e, idx) in events" :key="idx">
                <hr v-if="idx > 0" class="bg-base-300" />
                <div class="timeline-middle">
                  <span
                    class="grid size-6 place-items-center rounded-full ring-4 ring-base-100"
                    :class="eventTone(e.status)"
                  >
                    <AppIcon :name="eventIcon(e.status)" class="size-3.5" />
                  </span>
                </div>
                <div class="timeline-end">
                  <div class="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                    <p class="text-sm font-semibold">
                      {{ e.component || 'Service' }} changed to
                      {{ statusMeta(e.status).label }}
                    </p>
                  </div>
                  <p class="mt-0.5 text-xs leading-relaxed text-base-content/45">
                    Changed <LiveAgo :at="e.changedAt" long />
                  </p>
                </div>
                <hr v-if="idx < events.length - 1" class="bg-base-300" />
              </li>
            </ul>
            <p v-else class="mt-4 text-sm text-base-content/50">No status changes recorded yet.</p>
          </div>
        </div>

        <!-- Logs, staff and owner only -->
        <div v-if="tab === 'logs'" role="tabpanel" class="p-4 sm:p-5">
          <FetchLog :slug="vendor.slug" :owner-id="ownerId" :monitor="isMonitor" flush />
        </div>
      </div>

      <p v-if="isMonitor" class="text-xs text-base-content/45">
        User monitor<template v-if="vendor.ownerName">
          &middot; Monitored by {{ vendor.ownerName }}</template
        >
      </p>
    </div>

    <aside class="space-y-5 lg:sticky lg:top-24" aria-label="Service details and group">
      <div v-if="group && sidebarRows.length" class="card border border-base-300 bg-base-100 shadow-sm">
        <div class="card-body p-5">
          <div class="flex items-center justify-between gap-2">
            <h2 class="text-sm font-bold tracking-tight">More from {{ group.name }}</h2>
            <NuxtLink
              :to="`/groups/${group.slug}`"
              class="text-[11px] font-semibold whitespace-nowrap text-primary hover:underline"
            >
              View all {{ group.services.length }}
            </NuxtLink>
          </div>
          <div class="mt-2">
            <NuxtLink
              v-for="row in sidebarRows"
              :key="row.service.slug"
              :to="`/${row.service.slug}`"
              class="sidebar-link-row"
              :class="{ 'is-current': row.current }"
              :aria-current="row.current ? 'page' : undefined"
            >
              <span class="min-w-0">
                <span class="block text-sm font-semibold">{{ sidebarName(row.service) }}</span>
                <span class="mt-0.5 block font-mono text-[10px] text-base-content/35">
                  {{ sidebarMeta(row) }}
                </span>
              </span>
              <StatusBadge :status="row.service.status" size="xs" />
            </NuxtLink>
          </div>
        </div>
      </div>
      <div
        class="rounded-xl border border-base-300/70 bg-base-100/50 p-4 text-[11px] leading-relaxed text-base-content/45"
      >
        <p class="flex items-start gap-2">
          <AppIcon name="info" class="mt-0.5 size-3.5 shrink-0" />
          <span>{{ infoNote }}</span>
        </p>
      </div>
    </aside>
  </div>
</template>

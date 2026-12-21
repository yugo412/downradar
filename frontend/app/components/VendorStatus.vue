<script setup lang="ts">
import type {
  AlertState,
  ChannelDeliveryStatus,
  ComponentHistory,
  ComponentHistoryDay,
  ComponentStatus,
  VendorDetail,
} from '~/types/api'

const props = defineProps<{ vendor: VendorDetail; ownerId?: number }>()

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

// The badge counts are counted after the search, so the number next to a state
// always agrees with the rows underneath it.
const statusFilter = ref<string[]>([])
const hiddenOnly = ref(false)
const hiddenCount = computed(() => matched.value.filter((c) => c.hidden).length)
const visibilityMatched = computed(() =>
  canManageServices.value && hiddenOnly.value
    ? matched.value.filter((c) => c.hidden)
    : matched.value,
)
const statusOptions = computed(() =>
  statusCounts(visibilityMatched.value, (c) => c.status, statusFilter.value),
)

// A header sorts itself first in its own natural direction: names A to Z,
// states worst first, and the newest change first. The query carries the sort so
// a copied link opens the same view.
type SortKey = 'name' | 'state' | 'since'

const sortColumns: { key: SortKey; label: string }[] = [
  { key: 'name', label: 'Component' },
  { key: 'state', label: 'State' },
  { key: 'since', label: 'Since' },
]

const naturalAsc: Record<SortKey, boolean> = {
  name: true,
  state: false,
  since: false,
}

const route = useRoute()
const router = useRouter()

// The parts of the page are tabs rather than one long scroll, and the open tab
// is part of the address. The public tabs can be read from the query on the
// server; the log is staff and owner only, so it joins after the session is
// known and is never part of the cached page.
type PublicTab = 'components' | 'incidents' | 'recent'
type Tab = PublicTab | 'alert' | 'logs'

const tabGroup = useId()

// Staff manage what the public page shows from this same list. The public read
// never carries a hidden component, so staff need the list that includes them;
// it is fetched in the browser so the cached page stays the same for everyone.
const adminComponents = ref<ComponentStatus[] | null>(null)
const components = computed(() =>
  canManageServices.value && adminComponents.value
    ? adminComponents.value
    : props.vendor.componentsList ?? [],
)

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

watch(
  () => props.vendor.slug,
  () => {
    openHistory.value = null
    historyByComponent.value = {}
    historyError.value = ''
    historyBusy.value = ''
    if (isMonitor.value && tab.value === 'incidents') {
      selectTab('components')
    }
    void loadAdminComponents()
  },
)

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
    await loadAdminComponents()
  } catch (err) {
    hideError.value = apiError(err, 'Could not change what the page shows.')
  } finally {
    hideBusy.value = ''
  }
}

// A component's 60-day bar is read only when its row is opened, so a vendor
// with hundreds of components does not carry every bar in its page payload.
const openHistory = ref<string | null>(null)
const historyByComponent = ref<Record<string, ComponentHistory>>({})
const historyBusy = ref('')
const historyError = ref('')

const openHistoryData = computed(() =>
  openHistory.value ? (historyByComponent.value[openHistory.value] ?? null) : null,
)
const openHistoryEmpty = computed(
  () => !openHistoryData.value?.days.some((day) => day.status),
)

// Same colours as the state badges, with the unknown state kept grey as its
// badge is, and a day with no recorded state faded out.
const HISTORY_CLASS: Record<string, string> = {
  ok: 'bg-success',
  maintenance: 'bg-info',
  degraded: 'bg-warning',
  partial: 'bg-warning',
  major: 'bg-error',
  unknown: 'bg-base-content/25',
}

function historyClass(status: string): string {
  return HISTORY_CLASS[status] ?? 'bg-base-content/10'
}

function dayLabel(day: string): string {
  const parsed = new Date(`${day}T00:00:00Z`)
  if (Number.isNaN(parsed.getTime())) return day
  return parsed.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' })
}

function dayTooltip(day: ComponentHistoryDay): string {
  return `${dayLabel(day.date)} · ${day.status ? statusMeta(day.status).label : 'No data'}`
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
    // browser's distance from UTC in minutes east of it.
    const offset = -new Date().getTimezoneOffset()
    const answer = await $fetch<ComponentHistory>(
      `/api/v1/vendors/${encodeURIComponent(props.vendor.slug)}/component-history`,
      { query: { sourceId: component.sourceId, offset } },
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

// The alert belongs to the visitor, so its state is read in the browser and the
// cached page never carries it. The bell in the header asks the same endpoint
// when the page opens; this asks when the tab is opened.
const alertState = ref<AlertState | null>(null)
const alertLoading = ref(false)
const alertError = ref('')

watch(
  [tab, user],
  () => {
    if (tab.value !== 'alert' || !user.value) {
      alertState.value = null
      alertError.value = ''
      return
    }
    void loadAlert()
  },
  { immediate: true },
)

async function loadAlert() {
  alertLoading.value = true
  alertError.value = ''
  try {
    alertState.value = await $fetch<AlertState>(`/api/v1/vendors/${props.vendor.slug}/alerts`)
  } catch (err) {
    alertError.value = apiError(err, 'Could not read your alert.')
  } finally {
    alertLoading.value = false
  }
}

const watchedComponents = computed(() => {
  const ids = alertState.value?.components ?? []
  return ids.map((id) => components.value.find((c) => c.sourceId === id)?.name ?? id)
})

type AlertChannelRow = {
  kind: string
  label: string
  detail: string
  reportsOn: string
  paused: boolean
  lastSuccessAt: string | null
  lastAttemptAt: string | null
  lastError: string
}

function deliveryOf(kind: string): ChannelDeliveryStatus | undefined {
  return alertState.value?.channelStatus?.find((status) => status.kind === kind)
}

const targetsText = computed(() => {
  const state = alertState.value
  const whole = Boolean(state?.wholeService)
  const names = watchedComponents.value
  if (whole && names.length) return `The whole service and the components ${names.join(', ')}`
  if (whole) return 'The whole service'
  if (names.length) return `The components ${names.join(', ')}`
  return 'No target is set'
})

function channelRow(
  kind: string,
  label: string,
  detail: string,
  paused: boolean,
  reportsOn = targetsText.value,
): AlertChannelRow {
  const delivery = deliveryOf(kind)
  return {
    kind,
    label,
    detail,
    reportsOn,
    paused,
    lastSuccessAt: delivery?.successAt ?? null,
    lastAttemptAt: delivery?.attemptAt ?? null,
    lastError: delivery?.error ?? '',
  }
}

const alertChannels = computed<AlertChannelRow[]>(() => {
  const state = alertState.value
  if (!state?.subscribed) return []

  const rows: AlertChannelRow[] = []
  if (state.email) {
    rows.push(channelRow('email', 'Email', state.email, Boolean(state.emailPaused)))
  }
  if (state.webhook) {
    const auth = state.webhook.auth === 'standard' ? 'Standard Webhooks' : 'Custom headers'
    rows.push(
      channelRow(
        'webhook',
        'Webhook',
        [state.webhook.method, state.webhook.url, auth].filter(Boolean).join(' · '),
        Boolean(state.webhookPaused),
        'The whole service and every component',
      ),
    )
  }
  if (state.telegram) {
    rows.push(channelRow('telegram', 'Telegram', state.telegram, Boolean(state.telegramPaused)))
  }
  if (state.slack) {
    rows.push(
      channelRow(
        'slack',
        'Slack',
        state.slackChannel || 'Connected channel',
        Boolean(state.slackPaused),
      ),
    )
  }
  if (state.discord) {
    rows.push(
      channelRow(
        'discord',
        'Discord',
        state.discordChannel || 'Connected channel',
        Boolean(state.discordPaused),
      ),
    )
  }
  if (state.lark) {
    rows.push(channelRow('lark', 'Lark', state.lark || 'Group webhook', Boolean(state.larkPaused)))
  }
  if (state.teams) {
    rows.push(
      channelRow('teams', 'Teams', 'Workflow webhook', Boolean(state.teamsPaused)),
    )
  }
  if (state.ntfy) {
    rows.push(channelRow('ntfy', 'ntfy', state.ntfy || 'Topic', Boolean(state.ntfyPaused)))
  }
  return rows
})

const showLogs = computed(
  () => canManageServices.value || (props.ownerId != null && props.ownerId === user.value?.id),
)

function syncTabFromQuery() {
  const wanted = String(route.query.tab ?? '')
  if (wanted === 'logs') {
    tab.value = showLogs.value ? 'logs' : 'components'
    return
  }
  if (wanted === 'alert') {
    tab.value = user.value ? 'alert' : 'components'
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

// The alert tab cannot be opened while signed out, so the query is followed back
// to the public tabs when the session ends, and restored when it arrives.
watch(user, (current) => {
  if (!current && tab.value === 'alert') {
    selectTab('components')
  } else if (current && String(route.query.tab ?? '') === 'alert') {
    tab.value = 'alert'
  }
})

onMounted(() => {
  if (showLogs.value && String(route.query.tab ?? '') === 'logs') {
    tab.value = 'logs'
  }
  if (user.value && String(route.query.tab ?? '') === 'alert') {
    tab.value = 'alert'
  }
})

function isSortKey(value: string): value is SortKey {
  return sortColumns.some((column) => column.key === value)
}

function requestedSort(): { key: SortKey; asc: boolean } {
  const requested = String(route.query.sort ?? '')
  const key = isSortKey(requested) ? requested : 'name'
  return { key, asc: String(route.query.dir ?? '') !== 'desc' }
}

const initialSort = requestedSort()
const sortKey = ref<SortKey>(initialSort.key)
const sortAsc = ref(initialSort.asc)

function sortBy(key: SortKey) {
  if (sortKey.value === key) {
    sortAsc.value = !sortAsc.value
  } else {
    sortKey.value = key
    sortAsc.value = naturalAsc[key]
  }
  syncSortUrl()
}

function syncSortUrl() {
  const query = { ...route.query, sort: sortKey.value }
  if (sortAsc.value) {
    delete query.dir
  } else {
    query.dir = 'desc'
  }
  router.replace({ query })
}

watch(
  () => [route.query.sort, route.query.dir],
  () => {
    const next = requestedSort()
    sortKey.value = next.key
    sortAsc.value = next.asc
  },
)

function sortState(key: SortKey): 'none' | 'ascending' | 'descending' {
  if (sortKey.value !== key) return 'none'
  return sortAsc.value ? 'ascending' : 'descending'
}

function changedAt(component: ComponentStatus): number | null {
  if (!component.changedAt) return null
  const time = Date.parse(component.changedAt)
  return Number.isNaN(time) ? null : time
}

function compareComponents(a: ComponentStatus, b: ComponentStatus): number {
  if (sortKey.value === 'name') {
    return a.name.localeCompare(b.name) * (sortAsc.value ? 1 : -1)
  }
  if (sortKey.value === 'state') {
    const rank = severity(a.status) - severity(b.status)
    if (rank !== 0) return rank * (sortAsc.value ? 1 : -1)
    return a.name.localeCompare(b.name)
  }

  const left = changedAt(a)
  const right = changedAt(b)
  if (left === null && right === null) return a.name.localeCompare(b.name)
  if (left === null) return 1
  if (right === null) return -1
  if (left === right) return a.name.localeCompare(b.name)
  return (left - right) * (sortAsc.value ? 1 : -1)
}

const filteredComponents = computed(() => {
  if (!statusFilter.value.length) return visibilityMatched.value
  return visibilityMatched.value.filter((c) => statusFilter.value.includes(c.status))
})

const shownComponents = computed(() => [...filteredComponents.value].sort(compareComponents))

type ComponentGroup = {
  key: string
  name: string
  components: ComponentStatus[]
}

function groupKey(component: ComponentStatus): string {
  const name = (component.group ?? '').trim()
  return name ? `group:${name}` : 'ungrouped'
}

// A vendor that reports component groups gets a heading row per group, in the
// order the API sent them. Rows sort within each group, and a vendor with no
// groups keeps one unheaded flat list.
const shownGroups = computed<ComponentGroup[]>(() => {
  const hasGroups = filteredComponents.value.some((c) => (c.group ?? '').trim() !== '')
  if (!hasGroups) {
    return [{ key: 'ungrouped', name: '', components: shownComponents.value }]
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
    ordered.push(section)
  }
  for (const [key, section] of sections) {
    if (!seen.has(key)) ordered.push(section)
  }

  return ordered
})
</script>

<template>
  <div>
    <section
      v-if="vendor.generatedSummary?.text"
      class="mb-8 rounded-box border border-primary/20 border-l-4 border-l-primary bg-base-100 p-5 shadow-sm"
    >
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="flex items-center gap-3">
          <span
            class="flex size-8 shrink-0 items-center justify-center rounded-full bg-primary text-primary-content shadow-sm"
          >
            <svg
              xmlns="http://www.w3.org/2000/svg"
              class="size-4"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.5"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path
                d="M9.813 15.904 9 18.75l-.813-2.846a4.5 4.5 0 0 0-3.09-3.09L2.25 12l2.846-.813a4.5 4.5 0 0 0 3.09-3.09L9 5.25l.813 2.846a4.5 4.5 0 0 0 3.09 3.09L15.75 12l-2.846.813a4.5 4.5 0 0 0-3.09 3.09ZM18.259 8.715 18 9.75l-.259-1.035a3.375 3.375 0 0 0-2.455-2.456L14.25 6l1.036-.259a3.375 3.375 0 0 0 2.455-2.456L18 2.25l.259 1.035a3.375 3.375 0 0 0 2.456 2.456L21.75 6l-1.035.259a3.375 3.375 0 0 0-2.456 2.456Z"
              />
            </svg>
          </span>
          <div>
            <h2 class="text-sm font-semibold">Generated summary</h2>
            <p class="text-xs opacity-60">Written from the official status data</p>
          </div>
        </div>
        <span class="text-xs tabular-nums opacity-50">
          Generated <LocalTime :at="vendor.generatedSummary.generatedAt" />
        </span>
      </div>
      <p class="mt-4 text-[15px] leading-7 text-base-content/85">
        {{ vendor.generatedSummary.text }}
      </p>
    </section>

    <details
      v-if="openIncidents.length"
      class="collapse collapse-arrow mb-6 rounded-box border border-base-300 bg-base-100 shadow-sm"
      open
    >
      <summary class="collapse-title flex items-center gap-2 font-semibold">
        <span class="badge badge-warning badge-sm">{{ openIncidents.length }}</span>
        <span>Open incident{{ openIncidents.length > 1 ? 's' : '' }}</span>
      </summary>
      <div class="collapse-content">
        <ul class="list-disc list-inside text-sm">
          <li v-for="i in openIncidents" :key="i.sourceId">{{ i.name }}</li>
        </ul>
      </div>
    </details>

    <LiftedTabs label="Service details">
      <template #tabs>
        <label
          v-for="t in publicTabs"
          :key="t.value"
          class="tab flex-none cursor-pointer whitespace-nowrap"
          :class="{ 'tab-active': tab === t.value }"
        >
          <input
            type="radio"
            class="sr-only"
            :name="tabGroup"
            :checked="tab === t.value"
            @change="selectTab(t.value)"
          />
          {{ t.label }}
        </label>

        <ClientOnly>
          <label
            class="tab flex-none whitespace-nowrap"
            :class="{
              'tab-active': tab === 'alert',
              'tab-disabled': !user,
              'cursor-pointer': user,
            }"
            :aria-disabled="!user"
            :title="user ? undefined : 'Sign in to set an alert'"
          >
            <input
              type="radio"
              class="sr-only"
              :name="tabGroup"
              :checked="tab === 'alert'"
              :disabled="!user"
              @change="selectTab('alert')"
            />
            Alert
          </label>
          <template #fallback>
            <label class="tab tab-disabled flex-none whitespace-nowrap" title="Sign in to set an alert">
              Alert
            </label>
          </template>
        </ClientOnly>

        <ClientOnly>
          <template v-if="showLogs">
            <label
              class="tab flex-none cursor-pointer whitespace-nowrap"
              :class="{ 'tab-active': tab === 'logs' }"
            >
              <input
                type="radio"
                class="sr-only"
                :name="tabGroup"
                :checked="tab === 'logs'"
                @change="selectTab('logs')"
              />
              Logs
            </label>
          </template>
        </ClientOnly>
      </template>

      <section v-if="tab === 'components'">
        <h2 class="mb-3 text-lg font-semibold">Components</h2>

        <input
          v-if="components.length"
          v-model="search"
          type="search"
          class="input input-bordered mb-3 w-full"
          placeholder="Search components"
          aria-label="Search components"
        />

        <StatusFilter
          v-model="statusFilter"
          :statuses="statusOptions"
          label="Filter components by state"
          class="mb-3"
          @clear="hiddenOnly = false"
        >
          <FilterChip
            v-if="canManageServices && (hiddenCount || hiddenOnly)"
            v-model="hiddenOnly"
            label="Hidden"
            :count="hiddenCount"
          />
        </StatusFilter>

        <p v-if="hideError" role="alert" class="mb-3 text-sm text-error">{{ hideError }}</p>

        <div class="overflow-x-auto bg-base-100 border border-base-300 rounded-box shadow-sm">
          <table class="table">
            <thead>
              <tr>
                <th
                  v-for="col in sortColumns"
                  :key="col.key"
                  :aria-sort="sortState(col.key)"
                  :class="col.key === 'since' ? 'text-right' : ''"
                >
                  <button
                    type="button"
                    class="inline-flex cursor-pointer select-none items-center gap-1 whitespace-nowrap"
                    @click="sortBy(col.key)"
                  >
                    {{ col.label }}
                    <span
                      aria-hidden="true"
                      :class="sortKey === col.key ? '' : 'opacity-40'"
                    >
                      {{ sortKey === col.key ? (sortAsc ? '↑' : '↓') : '↕' }}
                    </span>
                  </button>
                </th>
              </tr>
            </thead>
            <tbody>
              <template v-for="section in shownGroups" :key="section.key">
                <tr v-if="section.name" class="bg-base-200">
                  <th colspan="3" scope="colgroup" class="py-2 text-sm font-semibold">
                    <span class="inline-flex items-baseline gap-2">
                      {{ section.name }}
                      <span class="text-xs font-normal tabular-nums opacity-60">
                        {{ section.components.length }}
                      </span>
                    </span>
                  </th>
                </tr>
                <template v-for="c in section.components" :key="c.sourceId">
                  <tr>
                    <td class="font-medium">
                      <button
                        type="button"
                        class="link inline-flex items-center gap-1 text-left"
                        :aria-expanded="openHistory === c.sourceId"
                        :aria-controls="`component-history-${c.sourceId}`"
                        @click="toggleHistory(c)"
                      >
                        <svg
                          class="h-3.5 w-3.5 shrink-0 transition-transform"
                          :class="openHistory === c.sourceId ? 'rotate-90' : ''"
                          viewBox="0 0 20 20"
                          fill="currentColor"
                          aria-hidden="true"
                        >
                          <path
                            fill-rule="evenodd"
                            d="M7.21 14.77a.75.75 0 01.02-1.06L11.168 10 7.23 6.29a.75.75 0 111.04-1.08l4.5 4.25a.75.75 0 010 1.08l-4.5 4.25a.75.75 0 01-1.06-.02z"
                            clip-rule="evenodd"
                          />
                        </svg>
                        {{ c.name }}
                      </button>
                      <span v-if="c.hidden" class="badge badge-ghost badge-sm ml-1">Hidden</span>
                      <div
                        v-if="c.url && isOwner"
                        class="mt-0.5 break-all font-mono text-xs font-normal opacity-50"
                      >
                        {{ c.url }}
                        <span class="ml-1 badge badge-ghost badge-xs">Visible only to you</span>
                      </div>
                    </td>
                    <td><StatusBadge :status="c.status" size="sm" /></td>
                    <td class="whitespace-nowrap text-right text-sm opacity-60">
                      <LiveAgo :at="c.changedAt" />
                    </td>
                  </tr>
                  <tr v-if="openHistory === c.sourceId" :id="`component-history-${c.sourceId}`">
                    <td colspan="3" class="bg-base-200/30">
                      <div class="rounded-box border border-base-300 bg-base-100 p-4">
                        <div class="flex flex-wrap items-center justify-between gap-2 text-sm">
                          <div class="flex flex-wrap items-center gap-2">
                            <span class="font-medium">{{ c.name }}</span>
                            <span :class="statusMeta(c.status).ink">
                              {{ statusMeta(c.status).label }}
                            </span>
                          </div>
                          <button
                            v-if="canManageServices"
                            type="button"
                            class="btn btn-ghost btn-xs"
                            :disabled="hideBusy === c.sourceId"
                            @click="setComponentHidden(c, !c.hidden)"
                          >
                            <span
                              v-if="hideBusy === c.sourceId"
                              class="loading loading-spinner loading-xs"
                            />
                            {{ c.hidden ? 'Show on the page' : 'Hide from the page' }}
                          </button>
                        </div>

                        <div
                          v-if="historyBusy === c.sourceId"
                          class="flex justify-center py-6"
                        >
                          <span class="loading loading-spinner loading-sm" />
                        </div>
                        <p
                          v-else-if="historyError"
                          role="alert"
                          class="py-4 text-sm text-error"
                        >
                          {{ historyError }}
                        </p>
                        <template v-else-if="openHistoryData">
                          <div
                            class="mt-3 flex h-8 items-stretch gap-[2px]"
                            role="img"
                            :aria-label="`Status history of ${c.name} over the last ${openHistoryData.days.length} days`"
                          >
                            <div
                              v-for="day in openHistoryData.days"
                              :key="day.date"
                              class="tooltip tooltip-top min-w-0 flex-1"
                              :data-tip="dayTooltip(day)"
                            >
                              <span
                                class="block h-full w-full rounded-[2px]"
                                :class="historyClass(day.status)"
                              />
                            </div>
                          </div>
                          <div class="mt-2 flex items-center justify-between text-xs opacity-60">
                            <span>{{ openHistoryData.days.length }} Days Ago</span>
                            <span>Today</span>
                          </div>
                          <p v-if="openHistoryEmpty" class="mt-2 text-xs opacity-60">
                            No status has been recorded for this component yet.
                          </p>
                        </template>
                      </div>
                    </td>
                  </tr>
                </template>
              </template>
              <tr v-if="!shownComponents.length">
                <td colspan="3" class="text-center opacity-60">
                  <template v-if="!components.length">No components reported yet.</template>
                  <template v-else-if="hiddenOnly && !hiddenCount">
                    <template v-if="needle">
                      No hidden component matches “{{ search.trim() }}”.
                    </template>
                    <template v-else>No hidden components.</template>
                  </template>
                  <template v-else-if="!matched.length">
                    No component matches “{{ search.trim() }}”.
                  </template>
                  <template v-else>No component is in the states you picked.</template>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-else-if="!isMonitor && tab === 'incidents'">
        <h2 class="mb-3 text-lg font-semibold">Incidents</h2>

        <ul
          v-if="incidents.length"
          class="timeline timeline-vertical timeline-shared"
        >
          <li v-for="(i, idx) in incidents" :key="i.sourceId">
            <hr v-if="idx > 0" />
            <div class="timeline-start hidden justify-self-start whitespace-nowrap text-xs opacity-60 md:block">
              <LiveAgo :at="i.startedAt" long />
            </div>
            <div class="timeline-middle">
              <svg
                v-if="i.resolvedAt"
                xmlns="http://www.w3.org/2000/svg"
                viewBox="0 0 20 20"
                fill="currentColor"
                class="h-5 w-5 text-success"
                aria-hidden="true"
              >
                <path
                  fill-rule="evenodd"
                  d="M10 18a8 8 0 100-16 8 8 0 000 16zm3.857-9.809a.75.75 0 00-1.214-.882l-3.483 4.79-1.88-1.88a.75.75 0 10-1.06 1.061l2.5 2.5a.75.75 0 001.137-.089l4-5.5z"
                  clip-rule="evenodd"
                />
              </svg>
              <svg
                v-else
                xmlns="http://www.w3.org/2000/svg"
                viewBox="0 0 20 20"
                fill="currentColor"
                class="h-5 w-5 text-error"
                aria-hidden="true"
              >
                <path
                  fill-rule="evenodd"
                  d="M18 10a8 8 0 11-16 0 8 8 0 0116 0zm-8-5a.75.75 0 01.75.75v4.5a.75.75 0 01-1.5 0v-4.5A.75.75 0 0110 5zm0 10a1 1 0 100-2 1 1 0 000 2z"
                  clip-rule="evenodd"
                />
              </svg>
            </div>
            <div class="timeline-end timeline-box mb-3 w-full">
              <p class="mb-1 text-xs opacity-60 md:hidden">
                Started <LiveAgo :at="i.startedAt" long />
              </p>
              <div class="flex flex-wrap items-center gap-2">
                <span class="font-medium">{{ i.name }}</span>
                <span class="badge badge-ghost badge-sm">{{ i.status }}</span>
                <span v-if="i.impact" class="badge badge-sm">{{ i.impact }}</span>
              </div>
              <p class="mt-1 text-xs opacity-60">
                <template v-if="i.resolvedAt">
                  Resolved <LiveAgo :at="i.resolvedAt" long />
                </template>
                <template v-else>Ongoing</template>
              </p>
              <a
                v-if="i.url"
                :href="i.url"
                target="_blank"
                rel="noopener noreferrer"
                class="link text-xs"
              >
                Official notice
              </a>
            </div>
            <hr />
          </li>
        </ul>
        <p v-else class="text-sm opacity-60">No incidents reported.</p>
      </section>

      <section v-else-if="tab === 'recent'">
        <h2 class="mb-3 text-lg font-semibold">Recent status changes</h2>
        <ul
          v-if="events.length"
          class="timeline timeline-vertical timeline-shared"
        >
          <li v-for="(e, idx) in events" :key="idx">
            <hr v-if="idx > 0" />
            <div class="timeline-start hidden justify-self-start whitespace-nowrap text-xs opacity-60 md:block">
              <LiveAgo :at="e.changedAt" long />
            </div>
            <div class="timeline-middle">
              <svg
                xmlns="http://www.w3.org/2000/svg"
                viewBox="0 0 20 20"
                fill="currentColor"
                class="h-5 w-5 text-base-content/30"
                aria-hidden="true"
              >
                <path
                  fill-rule="evenodd"
                  d="M10 18a8 8 0 100-16 8 8 0 000 16zm3.857-9.809a.75.75 0 00-1.214-.882l-3.483 4.79-1.88-1.88a.75.75 0 10-1.06 1.061l2.5 2.5a.75.75 0 001.137-.089l4-5.5z"
                  clip-rule="evenodd"
                />
              </svg>
            </div>
            <div class="timeline-end timeline-box mb-2 w-full">
              <div class="flex flex-wrap items-center gap-2">
                <StatusBadge :status="e.status" size="sm" />
                <span v-if="e.component" class="text-sm opacity-80">{{ e.component }}</span>
              </div>
              <p class="mt-1 text-xs opacity-60 md:hidden">
                <LiveAgo :at="e.changedAt" long />
              </p>
            </div>
            <hr />
          </li>
        </ul>
        <p v-else class="text-sm opacity-60">No status changes recorded yet.</p>
      </section>
      <section v-if="user && tab === 'alert'">
        <h2 class="mb-3 text-lg font-semibold">Alert</h2>

        <div v-if="alertLoading" class="flex justify-center py-6">
          <span class="loading loading-spinner loading-sm" />
        </div>
        <p v-else-if="alertError" role="alert" class="alert alert-error">{{ alertError }}</p>
        <template v-else-if="alertState?.subscribed">
          <div class="flex flex-wrap items-center gap-2">
            <p class="text-sm">You have an alert for this service.</p>
            <span
              class="badge badge-sm"
              :class="alertState?.paused ? 'badge-warning' : 'badge-success'"
            >
              {{ alertState?.paused ? 'Paused' : 'Active' }}
            </span>
          </div>

          <h3 class="mt-4 text-sm font-medium">Channels</h3>
          <ul class="mt-2 divide-y divide-base-300 rounded-box border border-base-300">
            <li v-for="channel in alertChannels" :key="channel.kind" class="px-4 py-3">
              <div class="flex flex-wrap items-center gap-2">
                <span class="font-medium">{{ channel.label }}</span>
                <span
                  class="badge badge-sm"
                  :class="channel.paused ? 'badge-warning' : 'badge-success'"
                >
                  {{ channel.paused ? 'Paused' : 'Active' }}
                </span>
              </div>
              <p class="mt-1 text-xs break-all opacity-70">
                <span class="font-medium">Sends to:</span> {{ channel.detail }}
              </p>
              <p class="mt-0.5 text-xs opacity-60">
                <span class="font-medium">Reports on:</span> {{ channel.reportsOn }}
              </p>
              <template v-if="channel.lastError">
                <p class="mt-1 text-xs text-error">
                  Last delivery failed
                  <LiveAgo v-if="channel.lastAttemptAt" :at="channel.lastAttemptAt" />
                </p>
                <p class="mt-0.5 break-words text-xs text-error">{{ channel.lastError }}</p>
              </template>
              <p
                v-else-if="channel.lastSuccessAt || channel.lastAttemptAt"
                class="mt-1 text-xs opacity-50"
              >
                Last delivered
                <LiveAgo :at="channel.lastSuccessAt ?? channel.lastAttemptAt" />
              </p>
            </li>
          </ul>
          <p v-if="!alertChannels.length" class="mt-2 text-sm opacity-70">
            It has no way to reach you right now.
          </p>

          <NuxtLink :to="`/alerts/${vendor.slug}`" class="btn btn-sm mt-4">
            Manage alert
          </NuxtLink>
        </template>
        <template v-else>
          <p class="text-sm">You do not have an alert for this service yet.</p>
          <NuxtLink :to="`/alerts/${vendor.slug}`" class="btn btn-sm mt-4">
            Set up an alert
          </NuxtLink>
        </template>
      </section>

      <section v-if="tab === 'logs'">
        <FetchLog :slug="vendor.slug" :owner-id="ownerId" :monitor="isMonitor" flush />
      </section>
    </LiftedTabs>

    <p v-if="isMonitor" class="mt-8 text-xs opacity-50">
      User monitor<template v-if="vendor.ownerName"> &middot; Monitored by {{ vendor.ownerName }}</template>
    </p>

    <p v-if="!isMonitor && vendor.url" class="mt-8 text-xs opacity-50">
      Source:
      <a :href="vendor.url" target="_blank" rel="noopener noreferrer" class="link break-all">
        {{ vendor.url }}
      </a>
    </p>
  </div>
</template>

<style scoped>
/* daisyUI gives every timeline row its own column widths, so a long relative
   date either clips or pushes that row's rail out of line. Sharing the columns
   through subgrid lets the date column size to the longest label while every
   dot stays on the same rail. */
.timeline.timeline-shared {
  display: grid;
  grid-template-columns: max-content auto minmax(0, 1fr);
}

.timeline.timeline-shared > li {
  display: grid;
  grid-template-columns: subgrid;
  grid-column: 1 / -1;
}
</style>

<script setup lang="ts">
import type {
  AdminProfile,
  AdminService,
  BulkCheckItem,
  BulkCheckJob,
  ServiceStatus,
} from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Manage services', robots: 'noindex, nofollow' })

// The stage a service is at, which is what the tabs narrow to: a suggestion
// waiting for a decision, one nothing can read, the live ones, the dead ends, and
// the rows that were taken off the site.
type Stage = 'all' | ServiceStatus | 'removed'

const stages: { value: Stage; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'proposed', label: 'Proposed' },
  { value: 'no_match', label: 'No match' },
  { value: 'published', label: 'Published' },
  { value: 'rejected', label: 'Rejected' },
  { value: 'removed', label: 'Removed' },
]

const route = useRoute()
const router = useRouter()
const { user, canManageServices, isAdmin } = useAuth()
const { format: formatLocal } = useLocalTime()

// Every filter and the sort live in the query string, so a view can be shared,
// bookmarked, or come back with the back button. Whatever the URL carries when
// the page opens is what the list starts with.
const requestedStage = String(route.query.filter ?? 'all') as Stage
const stage = ref<Stage>(stages.some((s) => s.value === requestedStage) ? requestedStage : 'all')

// The reported health, which is a different question from the stage: a service
// that is published can still be answering nothing. Several can be picked at
// once, so states arrive as a comma separated list.
const stateFilter = ref(
  String(route.query.state ?? '')
    .split(',')
    .map((state) => state.trim())
    .filter((state) => HEALTH_STATES.includes(state)),
)

const profile = ref(String(route.query.profile ?? ''))

// The input keeps its own value and the request is debounced, so typing does
// not fire one query per keystroke. The URL follows along, so a search is
// shareable and the back button works.
const searchInput = ref(String(route.query.q ?? ''))
const search = ref(searchInput.value.trim())

// The stage and the search go to the API. The health chips and the profile pick
// are applied here, because a chip carries how many rows are in that health,
// which cannot be counted from a list that is already narrowed to it.
const { data, pending, error, refresh } = useFetch<{ services: AdminService[]; count: number }>(
  () => `/api/v1/services?filter=all&q=${encodeURIComponent(search.value)}`,
)

// The list is fetched whole so every stage tab can count its rows without a
// second request. The tab then narrows the rows here, the way the health and
// profile filters already do.
const allServices = computed(() => {
  // Staff moderate the whole table, monitors included, so a row keeps its owner
  // and its kind here. A subscriber manages their monitors from /monitors, so
  // this list stays the status-page catalogue for them.
  const rows = (data.value?.services ?? []).filter(
    (service) => canManageServices.value || service.kind !== 'monitor',
  )
  // A subscriber cannot restore or purge a row once it is off the site, so it
  // leaves their list when it leaves the site. Staff still see it and decide.
  return canManageServices.value ? rows : rows.filter((service) => service.active)
})

function inStage(service: AdminService, target: Stage): boolean {
  if (target === 'all') return true
  if (target === 'removed') return !service.active
  return service.active && service.status === target
}

const services = computed(() => allServices.value.filter((service) => inStage(service, stage.value)))

// What every tab says before it is opened. The search has already narrowed the
// rows the API returned, so a count is what that stage would show under the
// search, without the health and profile chips on top of it.
const stageCounts = computed(() => {
  const counts: Record<Stage, number> = {
    all: 0,
    proposed: 0,
    no_match: 0,
    published: 0,
    rejected: 0,
    removed: 0,
  }
  for (const service of allServices.value) {
    counts.all += 1
    counts[service.active ? service.status : 'removed'] += 1
  }
  return counts
})

// Staff see every stage. A subscriber only ever sees one stage at a time, which
// they cannot switch from here, so their tab bar keeps just the one they asked
// for and the page looks the same as it did before the tabs.
const visibleStages = computed(() =>
  canManageServices.value ? stages : stages.filter((s) => s.value === stage.value),
)

// The adapter names, for the profile picker. Taken from the catalogue rather than
// from the rows on screen, so a profile can still be picked after a search that
// hides every service using it.
const { data: catalog } = useFetch<{ profiles: AdminProfile[] }>('/api/v1/profiles')

const profileOptions = computed(() => {
  const counts = new Map<string, number>()
  for (const service of services.value) {
    const name = service.profile || 'none'
    counts.set(name, (counts.get(name) ?? 0) + 1)
  }
  for (const entry of catalog.value?.profiles ?? []) {
    if (!counts.has(entry.name)) counts.set(entry.name, 0)
  }
  if (profile.value && !counts.has(profile.value)) counts.set(profile.value, 0)
  return [...counts.entries()]
    .sort((a, b) => a[0].localeCompare(b[0]))
    .map(([name, count]) => ({ name, count }))
})

const profileLabel = computed(() => profile.value || 'All profiles')
const profileOpen = ref(false)
const profileRoot = ref<HTMLElement | null>(null)

function chooseProfile(name: string) {
  profile.value = name === 'all' ? '' : name
  profileOpen.value = false
}

function closeProfileOnOutside(event: MouseEvent) {
  if (!profileOpen.value) return
  const root = profileRoot.value
  if (root && event.target instanceof Node && root.contains(event.target)) return
  profileOpen.value = false
}

function closeProfileOnEscape(event: KeyboardEvent) {
  if (event.key === 'Escape') profileOpen.value = false
}

onMounted(() => {
  document.addEventListener('click', closeProfileOnOutside)
  document.addEventListener('keydown', closeProfileOnEscape)
})

onBeforeUnmount(() => {
  document.removeEventListener('click', closeProfileOnOutside)
  document.removeEventListener('keydown', closeProfileOnEscape)
})

const byProfile = computed(() =>
  profile.value
    ? services.value.filter((service) => service.profile === profile.value)
    : services.value,
)

// The health chips count what the stage, the search and the profile left, so the
// number on one is what picking it would show. Worst first, and a chip that is
// already picked stays on the bar at zero so it can be picked off again.
const stateOptions = computed(() => {
  const counts = statusCounts(byProfile.value, (service) => service.state, stateFilter.value)
  const byStatus = new Map(counts.map((entry) => [entry.status, entry.count]))
  return HEALTH_STATES.map((status) => ({
    status,
    count: byStatus.get(status) ?? 0,
  })).sort((a, b) => severity(b.status) - severity(a.status) || a.status.localeCompare(b.status))
})

function toggleState(status: string) {
  stateFilter.value = stateFilter.value.includes(status)
    ? stateFilter.value.filter((value) => value !== status)
    : [...stateFilter.value, status]
}

function stateDotClass(status: string): string {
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

function sortArrow(key: SortKey): string {
  if (sortKey.value !== key) return '↕'
  return sortAsc.value ? '↑' : '↓'
}

function adminHost(value: string): string {
  return value.replace(/^https?:\/\//i, '').replace(/\/+$/, '')
}

const filtered = computed(() =>
  stateFilter.value.length
    ? byProfile.value.filter((service) => stateFilter.value.includes(service.state))
    : byProfile.value,
)
const created = computed(() => String(route.query.created ?? ''))

// The query carries the slug of a service that was just added, so the notice can
// say what became of it. A vendor that no profile could read is saved as
// no_match and waits for an adapter, which is worth explaining there.
const createdService = computed(() => allServices.value.find((s) => s.slug === created.value) ?? null)
const createdName = computed(() =>
  createdService.value ? serviceDisplayName(createdService.value) : created.value,
)
const createdParked = computed(() => createdService.value?.status === 'no_match')

// Sorting happens here rather than in the query, because every row is already in
// the page and a click should not wait for a round trip. A header sorts by itself
// first, and clicking the same one again turns it around. Until a header is
// clicked the list keeps the order the API sent, which is the one the stage tabs
// describe.
type SortKey = 'name' | 'status' | 'profile' | 'detected' | 'updated'

// The columns a reader compares, in the order the table shows them. The url and
// the actions are read, not sorted.
const sortColumns: { key: SortKey; label: string }[] = [
  { key: 'name', label: 'Service' },
  { key: 'status', label: 'Status' },
  { key: 'profile', label: 'Profile' },
  { key: 'detected', label: 'Last detect' },
  { key: 'updated', label: 'Updated' },
]

// ?sort=name&dir=desc. A key nobody knows counts as no key at all, so a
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

function sortField(service: AdminService, key: SortKey): string | number {
  switch (key) {
    case 'name':
      return serviceDisplayName(service)
    case 'status':
      return serviceStatusRank(service.status, service.active)
    case 'profile':
      return service.profile
    case 'detected':
      return service.lastDetectedAt ? Date.parse(service.lastDetectedAt) : 0
    case 'updated':
      return Date.parse(service.updatedAt)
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
// the API. The count under the search stays the size of the whole result, because
// that is the question a reader asks there.
const PAGE_SIZE = 25
const page = ref(1)

const pageCount = computed(() => Math.max(1, Math.ceil(sorted.value.length / PAGE_SIZE)))

// A page can lose its rows from under it, when a service is removed or the search
// narrows. Reading it clamped, rather than leaving it pointing past the end,
// keeps the list on screen.
const currentPage = computed(() => Math.min(page.value, pageCount.value))

const paged = computed(() =>
  sorted.value.slice((currentPage.value - 1) * PAGE_SIZE, currentPage.value * PAGE_SIZE),
)

const firstRow = computed(() => (sorted.value.length ? (currentPage.value - 1) * PAGE_SIZE + 1 : 0))
const lastRow = computed(() => Math.min(currentPage.value * PAGE_SIZE, sorted.value.length))

// A filter, a profile, a search or a sort is a new list, so it starts at the top.
watch([stage, stateFilter, profile, search, sortKey, sortAsc], () => {
  page.value = 1
})

// What a header says about the sort, to a reader and to a screen reader alike.
function sortState(key: SortKey) {
  if (sortKey.value !== key) return 'none'
  return sortAsc.value ? 'ascending' : 'descending'
}

// Everything Clear would put back: a stage, a health, a profile, or an order.
const clearable = computed(
  () =>
    stage.value !== 'all' ||
    stateFilter.value.length > 0 ||
    profile.value !== '' ||
    search.value !== '' ||
    sortKey.value !== '',
)

// Clear puts the list back to what the page opens with: every stage, every
// health, every profile, the search box, and the order the API sent.
let searchTimer: ReturnType<typeof setTimeout> | undefined

function clearList() {
  clearTimeout(searchTimer)
  stage.value = 'all'
  stateFilter.value = []
  profile.value = ''
  searchInput.value = ''
  search.value = ''
  sortKey.value = ''
  sortAsc.value = true
}

const editing = ref<AdminService | null>(null)
const removing = ref<AdminService | null>(null)
const removeBusy = ref(false)
const removeError = ref('')
const purging = ref<AdminService | null>(null)
const purgeBusy = ref(false)
const purgeError = ref('')
const actionError = ref('')
const actionNotice = ref('')
const retrying = ref('')
const rejecting = ref('')
const pausing = ref('')
const pinBusy = ref('')

// Bulk check is for the proposed review queue only. Selection can span pages so
// a queue of hundreds can still be checked in one go, while the backend keeps
// the actual page fetches bounded in a background job.
const selectedIds = ref<Set<number>>(new Set())
const bulkJob = ref<BulkCheckJob | null>(null)
const bulkBusy = ref(false)
const bulkError = ref('')
let bulkTimer: ReturnType<typeof setTimeout> | undefined
let bulkPolling = false

const bulkStage = computed(() => canManageServices.value && stage.value === 'proposed')
const proposedRows = computed(() =>
  allServices.value.filter(
    (service) => service.active && service.status === 'proposed' && service.kind === 'status_page',
  ),
)
const selectableIds = computed(() => new Set(proposedRows.value.map((service) => service.id)))
const selectableOnPage = computed(() =>
  paged.value.map((service) => service.id).filter((id) => selectableIds.value.has(id)),
)
const selectedCount = computed(
  () => [...selectedIds.value].filter((id) => selectableIds.value.has(id)).length,
)
const allPageSelected = computed(
  () =>
    selectableOnPage.value.length > 0 &&
    selectableOnPage.value.every((id) => selectedIds.value.has(id)),
)
const somePageSelected = computed(
  () =>
    selectableOnPage.value.some((id) => selectedIds.value.has(id)) && !allPageSelected.value,
)
const bulkRunning = computed(() => bulkJob.value?.status === 'running')
const bulkProgress = computed(() => {
  const job = bulkJob.value
  if (!job || job.total <= 0) return 0
  return Math.min(100, Math.round((job.processed / job.total) * 100))
})
const bulkPublished = computed(
  () => (bulkJob.value?.items ?? []).filter((item) => item.outcome === 'published'),
)
const bulkItemsById = computed(() => {
  const map = new Map<number, BulkCheckItem>()
  for (const item of bulkJob.value?.items ?? []) map.set(item.serviceId, item)
  return map
})

function normalizeJob(job: BulkCheckJob): BulkCheckJob {
  return { ...job, items: job.items ?? [] }
}

function toggleSelected(id: number) {
  const next = new Set(selectedIds.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  selectedIds.value = next
}

function togglePageSelection() {
  if (bulkRunning.value) return
  const next = new Set(selectedIds.value)
  if (allPageSelected.value) {
    for (const id of selectableOnPage.value) next.delete(id)
  } else {
    for (const id of selectableOnPage.value) next.add(id)
  }
  selectedIds.value = next
}

function selectAllProposed() {
  if (bulkRunning.value) return
  selectedIds.value = new Set(proposedRows.value.map((service) => service.id))
}

function clearSelection() {
  selectedIds.value = new Set()
}

function pruneSelection() {
  const next = new Set([...selectedIds.value].filter((id) => selectableIds.value.has(id)))
  if (next.size !== selectedIds.value.size) selectedIds.value = next
}

function stopBulkPoll() {
  clearTimeout(bulkTimer)
  bulkTimer = undefined
}

function scheduleBulkPoll(delay = 700) {
  stopBulkPoll()
  bulkTimer = setTimeout(() => void pollBulkJob(), delay)
}

async function pollBulkJob() {
  const job = bulkJob.value
  if (!job || bulkPolling) return
  bulkPolling = true

  try {
    const res = await $fetch<{ job: BulkCheckJob }>(
      `/api/v1/staff/services/bulk-check/${job.id}`,
    )
    const next = normalizeJob(res.job)
    bulkJob.value = next
    if (next.status === 'running') {
      scheduleBulkPoll()
      return
    }
    stopBulkPoll()
    selectedIds.value = new Set()
    await refresh()
    pruneSelection()
  } catch (err) {
    bulkError.value = apiError(err, 'Could not read the bulk check progress.')
    scheduleBulkPoll(1500)
  } finally {
    bulkPolling = false
  }
}

async function startBulkCheck() {
  const ids = [...selectedIds.value].filter((id) => selectableIds.value.has(id))
  if (!ids.length || bulkRunning.value || bulkBusy.value) return

  bulkBusy.value = true
  bulkError.value = ''
  actionError.value = ''
  actionNotice.value = ''

  try {
    const res = await $fetch<{ job: BulkCheckJob }>('/api/v1/staff/services/bulk-check', {
      method: 'POST',
      body: { ids },
    })
    bulkJob.value = normalizeJob(res.job)
    if (bulkJob.value.status === 'running') scheduleBulkPoll(300)
    else await pollBulkJob()
  } catch (err) {
    // Another staff member may have started a job first. Attaching to that job
    // is more useful than showing the conflict as an error.
    const existing = (err as { data?: { job?: BulkCheckJob } })?.data?.job
    if (existing) {
      bulkJob.value = normalizeJob(existing)
      if (bulkJob.value.status === 'running') scheduleBulkPoll(300)
    } else {
      bulkError.value = apiError(err, 'Could not start the bulk check.')
    }
  } finally {
    bulkBusy.value = false
  }
}

function bulkRowItem(service: AdminService): BulkCheckItem | undefined {
  return bulkStage.value ? bulkItemsById.value.get(service.id) : undefined
}

function bulkRowClass(outcome: BulkCheckItem['outcome'] | undefined): string {
  switch (outcome) {
    case 'published':
      return 'badge-success'
    case 'unmatched':
      return 'badge-warning'
    case 'failed':
      return 'badge-error'
    case 'skipped':
      return 'badge-secondary'
    default:
      return 'badge-primary'
  }
}

function bulkRowLabel(outcome: BulkCheckItem['outcome'] | undefined): string {
  switch (outcome) {
    case 'published':
      return 'Published'
    case 'unmatched':
      return 'No match'
    case 'failed':
      return 'Failed'
    case 'skipped':
      return 'Skipped'
    default:
      return 'Checking'
  }
}

watch(stage, (value) => {
  if (value !== 'proposed') clearSelection()
})

// A job's results belong to the rows it was started for. Leaving the proposed
// tab clears the banner so its published links do not follow the reader around.
watch(stage, (value) => {
  if (value !== 'proposed' && !bulkRunning.value) bulkJob.value = null
})

onMounted(async () => {
  if (!canManageServices.value) return
  try {
    const res = await $fetch<{ job: BulkCheckJob | null }>(
      '/api/v1/staff/services/bulk-check/active',
    )
    if (res.job) {
      bulkJob.value = normalizeJob(res.job)
      if (bulkJob.value.status === 'running') scheduleBulkPoll(500)
    }
  } catch {
    // A failed lookup leaves the page usable; starting a new check still works.
  }
})

onBeforeUnmount(stopBulkPoll)

// The URL follows the page, so the view on screen is the one that can be linked
// to. Only the search term is followed the other way, because a shared link is
// how a search usually arrives.
function syncUrl() {
  const query: Record<string, string> = {}
  if (stage.value !== 'all') query.filter = stage.value
  if (stateFilter.value.length) query.state = stateFilter.value.join(',')
  if (profile.value) query.profile = profile.value
  if (search.value) query.q = search.value
  if (sortKey.value) {
    query.sort = sortKey.value
    if (!sortAsc.value) query.dir = 'desc'
  }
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

watch([stage, stateFilter, profile, sortKey, sortAsc], syncUrl)

// Follow the URL when it changes from somewhere else, such as the back button
// or a shared link, without fighting the typing above.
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

function ownsService(service: AdminService) {
  return Boolean(service.ownerId && service.ownerId === user.value?.id)
}

// Mirrors what the API enforces: the owner may always remove their own service,
// staff follow the catalogue rules.
function canRemove(service: AdminService) {
  if (service.kind === 'monitor') {
    return ownsService(service) || canManageServices.value
  }
  if (ownsService(service)) return true
  if (service.status === 'proposed') return canManageServices.value
  return isAdmin.value
}

// A force delete is for a row that is already off the site, and it is an admin's
// alone, which is what the API says too.
function canPurge(service: AdminService) {
  return !service.active && isAdmin.value
}

// Every name in this list opens the signed in view, which is where the fetch log
// and the components are, and which exists for a row at any stage. The slug under
// it opens the public page in a new tab instead, so a look at what visitors see
// does not cost the editor.
function detailLink(service: AdminService) {
  return `/manage/services/${service.slug}`
}

function removalMessage(service: AdminService | null) {
  if (!service) return ''
  if (service.kind === 'monitor') {
    return `${serviceDisplayName(service)} is taken off the site and stops being checked. Its history is kept.`
  }
  if (service.status === 'proposed') {
    return `${serviceDisplayName(service)} was only a suggestion, so it is deleted for good. Nothing else is affected.`
  }
  if (!canManageServices.value) {
    return `${serviceDisplayName(service)} is taken off the site and stops being checked. Its history is kept, and staff can restore it.`
  }
  return `${serviceDisplayName(service)} is taken off the site and stops being polled. Its history is kept, and you can restore it from the Removed filter.`
}

async function confirmRemove() {
  if (!removing.value) return

  removeBusy.value = true
  removeError.value = ''

  try {
    await $fetch(`/api/v1/services/${removing.value.slug}`, { method: 'DELETE' })
    removing.value = null
    await refresh()
  } catch (err) {
    removeError.value = apiError(err)
  } finally {
    removeBusy.value = false
  }
}

function purgeMessage(service: AdminService | null) {
  if (!service) return ''
  return `${serviceDisplayName(service)} is deleted for good, along with everything it has recorded: its components, its status events, its poll runs and every alert pointing at it, including alerts that belong to other people. Nothing brings it back.`
}

async function confirmPurge() {
  if (!purging.value) return

  purgeBusy.value = true
  purgeError.value = ''

  try {
    const name = purging.value.name
    await $fetch(`/api/v1/services/${purging.value.slug}?force=true`, { method: 'DELETE' })
    purging.value = null
    actionError.value = ''
    actionNotice.value = `${name} and its history are gone for good.`
    await refresh()
  } catch (err) {
    purgeError.value = apiError(err)
  } finally {
    purgeBusy.value = false
  }
}

async function rejectService(service: AdminService) {
  actionError.value = ''
  actionNotice.value = ''
  rejecting.value = service.slug

  try {
    await $fetch(`/api/v1/services/${service.slug}`, {
      method: 'PATCH',
      body: { status: 'rejected' },
    })
    actionNotice.value = `${serviceDisplayName(service)} is rejected.`
    await refresh()
  } catch (err) {
    actionError.value = apiError(err, 'Could not reject the service.')
  } finally {
    rejecting.value = ''
  }
}

async function restore(service: AdminService) {
  actionError.value = ''
  try {
    await $fetch(`/api/v1/services/${service.slug}`, {
      method: 'PATCH',
      body: { active: true },
    })
    await refresh()
  } catch (err) {
    actionError.value = apiError(err)
  }
}

// Pinning is the admin's. Any live, published row can be pinned; the poll that
// finds a pinned service operational again takes the pin down by itself.
function canPin(service: AdminService) {
  return (
    isAdmin.value &&
    service.active &&
    service.status === 'published' &&
    (service.kind !== 'monitor' || service.visibility === 'public')
  )
}

async function togglePin(service: AdminService) {
  actionError.value = ''
  actionNotice.value = ''
  pinBusy.value = service.slug

  try {
    const res = await $fetch<{ pinned: boolean }>(`/api/v1/services/${service.slug}/pin`, {
      method: 'POST',
      body: { pinned: !service.pinned },
    })
    actionNotice.value = res.pinned
      ? `${serviceDisplayName(service)} is pinned to the top of the board.`
      : `${serviceDisplayName(service)} is no longer pinned.`
    await refresh()
  } catch (err) {
    actionError.value = apiError(err)
  } finally {
    pinBusy.value = ''
  }
}

async function togglePolling(service: AdminService) {
  actionError.value = ''
  actionNotice.value = ''
  pausing.value = service.slug

  try {
    await $fetch(`/api/v1/services/${service.slug}`, {
      method: 'PATCH',
      body: { paused: !service.paused },
    })
    if (service.kind === 'monitor') {
      actionNotice.value = service.paused
        ? `${serviceDisplayName(service)} is being checked again.`
        : `${serviceDisplayName(service)} is paused. Checks stop and the last known state is kept.`
    } else {
      actionNotice.value = service.paused
        ? service.status === 'no_match'
          ? `${serviceDisplayName(service)} will be checked for a profile again.`
          : `${serviceDisplayName(service)} is being polled again.`
        : service.status === 'no_match'
          ? `${serviceDisplayName(service)} is paused. Detection will not run until it is resumed.`
          : `${serviceDisplayName(service)} is paused. Its page keeps the last known state and says it may be out of date.`
    }
    await refresh()
  } catch (err) {
    actionError.value = apiError(err, 'Could not change polling.')
  } finally {
    pausing.value = ''
  }
}

// A parked vendor is retried by the poller once an hour anyway; this is for
// when a profile has just been deployed and the wait is not wanted.
async function retryDetection(service: AdminService) {
  actionError.value = ''
  actionNotice.value = ''
  retrying.value = service.slug

  try {
    const result = await $fetch<{ profile: AdminProfile }>(
      `/api/v1/services/${service.slug}/detect`,
      { method: 'POST' },
    )
    actionNotice.value =
      `${serviceDisplayName(service)} is read by ${result.profile.name} now, so it is live and being polled.`
    await refresh()
  } catch (err) {
    actionError.value = apiError(err)
    // A failed attempt may be the one that paused the row, so the list is read
    // again rather than leaving the old state on screen.
    await refresh()
  } finally {
    retrying.value = ''
  }
}

async function onSaved() {
  editing.value = null
  await refresh()
}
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
            <template v-if="canManageServices">
              <li>
                <NuxtLink to="/manage/services" class="transition-colors hover:text-primary">
                  Admin
                </NuxtLink>
              </li>
              <li class="text-base-content/20">
                <AppIcon name="chevron-right" class="size-3.5" />
              </li>
            </template>
            <li aria-current="page" class="font-medium text-base-content/70">Services</li>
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
              <div class="flex flex-wrap items-center gap-2">
                <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                  Services
                </h1>
                <span
                  class="badge badge-soft badge-sm"
                  :class="canManageServices ? 'badge-primary' : 'badge-info'"
                >
                  {{ canManageServices ? 'Admin' : 'Your services' }}
                </span>
              </div>
              <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
                <template v-if="canManageServices">
                  Everything the catalogue holds, monitors included. Suggestions arrive as proposed
                  and wait here.
                </template>
                <template v-else>
                  Services you added. A new one is checked against every adapter, and it is
                  published once one can read its page.
                </template>
              </p>
            </div>
          </div>
        </div>
        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <NuxtLink
            to="/manage/services/new"
            class="btn btn-primary btn-sm h-10 gap-1.5 px-4"
          >
            <AppIcon name="plus" class="size-4" />
            Add service
          </NuxtLink>
        </div>
      </div>

      <AlertBox
        v-if="created"
        :tone="createdParked ? 'warning' : 'success'"
        role="status"
        :title="createdParked ? 'Service saved, not polled yet' : 'Service added'"
        class="mt-5"
      >
        <p v-if="createdParked && canManageServices">
          {{ createdName }} was saved, but no adapter profile can read its page yet, so it is not
          polled. A new profile has to be written for its platform before it can be; until then the
          poller keeps trying it, and Retry on its row runs that check right away.
        </p>
        <p v-else-if="createdParked">
          {{ createdName }} was saved. It is being checked against every adapter, and it is
          published once one can read its page. If none can, staff look at it and you can still find
          it here meanwhile.
        </p>
        <p v-else>{{ createdName }} was added and is live.</p>
        <NuxtLink
          :to="`/manage/services/${created}`"
          class="mt-1 inline-flex items-center gap-1 text-sm font-semibold text-primary hover:underline"
        >
          View detail
        </NuxtLink>
      </AlertBox>

      <AlertBox v-if="actionNotice" tone="success" role="status" title="Service updated" class="mt-5">
        {{ actionNotice }}
      </AlertBox>
      <AlertBox v-if="actionError" tone="error" title="Could not change this service" class="mt-5">
        {{ actionError }}
      </AlertBox>

      <AlertBox v-if="bulkError" tone="error" title="Bulk check" class="mt-4">
        {{ bulkError }}
      </AlertBox>

      <section
        v-if="bulkStage && bulkJob"
        class="mt-4 rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm sm:p-5"
        role="status"
        aria-live="polite"
        aria-label="Bulk check progress"
      >
        <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div class="min-w-0">
            <h2 class="flex items-center gap-2 text-sm font-bold tracking-tight">
              <span
                v-if="bulkRunning"
                class="loading loading-spinner loading-xs text-primary"
                aria-hidden="true"
              />
              <AppIcon v-else name="check" class="size-4 text-success" />
              <template v-if="bulkRunning">Checking proposed services</template>
              <template v-else-if="bulkJob.status === 'completed'">Bulk check finished</template>
              <template v-else>Bulk check interrupted</template>
            </h2>
            <p class="mt-1 text-xs leading-relaxed text-base-content/55">
              {{ bulkJob.processed }} / {{ bulkJob.total }} checked ·
              {{ bulkJob.published }} published ·
              {{ bulkJob.unmatched }} no match ·
              {{ bulkJob.failed }} failed
              <template v-if="bulkJob.skipped"> · {{ bulkJob.skipped }} skipped</template>
            </p>
            <p v-if="bulkJob.status === 'interrupted'" class="mt-1 text-xs text-warning">
              The job stopped before every row was checked. Unpublished rows are still proposed and
              can be checked again.
            </p>
          </div>
          <span class="shrink-0 text-xs font-semibold tabular-nums text-base-content/55">
            {{ bulkProgress }}%
          </span>
        </div>
        <div
          class="mt-3 h-2 overflow-hidden rounded-full bg-base-300/60"
          role="progressbar"
          aria-label="Bulk check progress"
          aria-valuemin="0"
          :aria-valuemax="bulkJob.total"
          :aria-valuenow="bulkJob.processed"
        >
          <div
            class="h-full rounded-full bg-primary transition-[width] duration-300"
            :style="{ width: `${bulkProgress}%` }"
          />
        </div>
        <div v-if="bulkPublished.length" class="mt-3">
          <p class="text-[11px] font-semibold tracking-wide text-base-content/45 uppercase">
            Published profiles
          </p>
          <div class="mt-1.5 flex flex-wrap gap-1.5">
            <NuxtLink
              v-for="item in bulkPublished"
              :key="item.serviceId"
              :to="`/${item.slug}`"
              target="_blank"
              rel="noopener noreferrer"
              class="inline-flex items-center gap-1 rounded-lg bg-success/10 px-2.5 py-1 text-xs font-semibold text-success hover:bg-success/15 hover:underline"
              :title="`Open /${item.slug} in a new tab`"
            >
              {{ item.name }}
              <AppIcon name="external" class="size-3 shrink-0" />
            </NuxtLink>
          </div>
        </div>
      </section>

      <section
        class="relative mt-6 rounded-2xl border border-base-300 bg-base-100 shadow-sm"
        aria-label="Service filters"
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
              placeholder="Search by name, slug, region, or url"
              aria-label="Search services by name, slug, region, or url"
              autocomplete="off"
            />
          </label>
          <div class="flex flex-wrap items-center gap-2">
            <div v-if="canManageServices" ref="profileRoot" class="relative">
              <button
                type="button"
                class="btn btn-outline btn-sm h-10 min-w-[10.5rem] justify-between gap-2 border-base-300 bg-base-100 px-3 text-xs font-medium"
                aria-haspopup="listbox"
                :aria-expanded="profileOpen"
                aria-controls="admin-profile-menu"
                @click="profileOpen = !profileOpen"
              >
                <span class="inline-flex min-w-0 items-center gap-2">
                  <AppIcon name="filter" class="size-3.5 text-base-content/40" />
                  <span class="truncate">{{ profileLabel }}</span>
                </span>
                <AppIcon name="chevron-down" class="size-3.5 text-base-content/35" />
              </button>
              <ul
                v-if="profileOpen"
                id="admin-profile-menu"
                class="absolute top-full left-0 right-auto z-30 mt-2 w-52 max-w-[calc(100vw-2rem)] rounded-xl border border-base-300 bg-base-100 p-1.5 shadow-xl sm:right-0 sm:left-auto"
                role="listbox"
                aria-label="Filter by profile"
              >
                <li>
                  <button
                    type="button"
                    class="flex w-full items-center justify-between rounded-lg px-2.5 py-2 text-left text-xs font-medium hover:bg-base-200"
                    @click="chooseProfile('all')"
                  >
                    All profiles <span class="text-base-content/35">{{ services.length }}</span>
                  </button>
                </li>
                <li v-for="option in profileOptions" :key="option.name">
                  <button
                    type="button"
                    class="flex w-full items-center justify-between rounded-lg px-2.5 py-2 text-left text-xs font-medium hover:bg-base-200"
                    @click="chooseProfile(option.name)"
                  >
                    <span class="truncate">{{ option.name }}</span>
                    <span class="text-base-content/35">{{ option.count }}</span>
                  </button>
                </li>
              </ul>
            </div>
            <button
              v-if="clearable"
              type="button"
              class="btn btn-text btn-sm h-10 gap-1.5 px-2.5 text-xs font-semibold text-primary"
              @click="clearList"
            >
              <AppIcon name="x" class="size-3.5" />Clear
            </button>
            <span v-if="pending" class="loading loading-spinner loading-sm opacity-60" />
          </div>
        </div>

        <div
          class="flex flex-wrap items-center gap-2 border-t border-base-300/70 px-3.5 py-3 sm:px-4"
        >
          <button
            v-for="option in stateOptions"
            :key="option.status"
            type="button"
            class="admin-status-chip"
            :aria-pressed="stateFilter.includes(option.status)"
            @click="toggleState(option.status)"
          >
            <span class="size-1.5 shrink-0 rounded-full" :class="stateDotClass(option.status)" />
            {{ statusMeta(option.status).label }}
            <span class="tabular-nums text-base-content/40">{{ option.count }}</span>
          </button>
        </div>

        <div class="border-t border-base-300/70 px-2 pt-1">
          <div
            class="tabs tabs-bordered detail-tabs w-full overflow-x-auto"
            role="tablist"
            aria-label="Filter by lifecycle"
          >
            <button
              v-for="s in visibleStages"
              :key="s.value"
              type="button"
              role="tab"
              class="tab gap-2 whitespace-nowrap"
              :class="stage === s.value ? 'tab-active' : ''"
              :aria-selected="stage === s.value"
              @click="stage = s.value"
            >
              {{ s.label }}
              <span class="tab-count-badge">{{ stageCounts[s.value] }}</span>
            </button>
          </div>
        </div>
      </section>

      <AlertBox v-if="error" tone="error" title="Could not load the services" class="mt-4">
        Try again in a moment.
      </AlertBox>

      <section
        class="mt-4 overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm"
        aria-labelledby="admin-table-title"
      >
        <div
          class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5"
        >
          <div class="min-w-0">
            <h2 id="admin-table-title" class="text-sm font-bold tracking-tight">
              Service catalogue
            </h2>
            <p class="mt-0.5 text-[11px] text-base-content/45">
              Edit a row, pause polling, or pin a service that needs attention.
            </p>
          </div>
          <p class="text-xs font-medium text-base-content/45" aria-live="polite">
            <template v-if="pending && !allServices.length">Loading services…</template>
            <template v-else>
              {{ sorted.length }} {{ sorted.length === 1 ? 'service' : 'services' }}
            </template>
          </p>
        </div>

        <div
          v-if="bulkStage && (proposedRows.length || bulkJob)"
          class="flex flex-col gap-3 border-b border-base-300/70 bg-base-200/35 px-4 py-3 sm:flex-row sm:items-center sm:justify-between sm:px-5"
          role="region"
          aria-label="Bulk check proposed services"
        >
          <div class="flex flex-wrap items-center gap-2 text-xs text-base-content/60">
            <template v-if="selectedCount">
              <span class="font-semibold text-base-content">{{ selectedCount }} selected</span>
              <span class="text-base-content/35" aria-hidden="true">·</span>
              <span>Only proposed services are checked.</span>
            </template>
            <span v-else-if="!bulkJob">
              Select proposed services to check their pages and publish the matches.
            </span>
            <span v-else class="font-medium text-base-content/60">
              Checked rows update below; published services move to Published.
            </span>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <button
              v-if="selectedCount > 0 && selectedCount < proposedRows.length"
              type="button"
              class="btn btn-text btn-xs h-8 px-2 text-xs font-semibold text-primary"
              :disabled="bulkRunning"
              @click="selectAllProposed"
            >
              Select all {{ proposedRows.length }} proposed
            </button>
            <button
              v-if="selectedCount > 0"
              type="button"
              class="btn btn-text btn-xs h-8 px-2 text-xs font-semibold text-base-content/60"
              :disabled="bulkRunning"
              @click="clearSelection"
            >
              Clear selection
            </button>
            <button
              type="button"
              class="btn btn-primary btn-sm h-9 gap-1.5"
              :disabled="!selectedCount || bulkRunning || bulkBusy"
              :title="
                selectedCount
                  ? `Run profile detection for ${selectedCount} selected proposed services`
                  : 'Select at least one proposed service first'
              "
              @click="startBulkCheck"
            >
              <span v-if="bulkRunning || bulkBusy" class="loading loading-spinner loading-xs" />
              <AppIcon v-else name="zap" class="size-3.5" />
              Check
            </button>
          </div>
        </div>

        <div v-if="pending && !allServices.length" class="flex justify-center py-16">
          <span class="loading loading-spinner" />
        </div>

        <div v-else-if="!sorted.length" class="px-6 py-16 text-center">
          <span
            class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-100 text-base-content/35 shadow-sm"
          >
            <AppIcon name="search" class="size-6" />
          </span>
          <h3 class="mt-4 text-base font-bold tracking-tight">
            <template v-if="search">No services match “{{ search }}”</template>
            <template v-else-if="stage !== 'all' || stateFilter.length || profile">
              Nothing here for that filter
            </template>
            <template v-else>No services here yet</template>
          </h3>
          <p class="mx-auto mt-1 max-w-sm text-sm leading-relaxed text-base-content/50">
            Try a different search, profile, status or lifecycle tab.
          </p>
          <button
            type="button"
            class="btn btn-outline btn-sm mt-5 gap-1.5 border-base-300 bg-base-100"
            @click="clearList"
          >
            <AppIcon name="x" class="size-3.5" />Clear filters
          </button>
        </div>

        <div v-else class="overflow-x-auto">
          <table class="admin-table w-full text-left">
            <thead>
              <tr>
                <th v-if="bulkStage" scope="col" class="bulk-check-col w-10 pr-0">
                  <input
                    type="checkbox"
                    class="checkbox checkbox-sm"
                    :checked="allPageSelected"
                    :indeterminate.prop="somePageSelected"
                    :disabled="bulkRunning || !selectableOnPage.length"
                    aria-label="Select all proposed services on this page"
                    @change="togglePageSelection"
                  />
                </th>
                <th scope="col" class="service-col min-w-[15rem]" :aria-sort="sortState('name')">
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary"
                    @click="sortBy('name')"
                  >
                    Service <span class="sort-indicator" aria-hidden="true">{{ sortArrow('name') }}</span>
                  </button>
                </th>
                <th scope="col" class="min-w-[10rem]" :aria-sort="sortState('status')">
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary"
                    @click="sortBy('status')"
                  >
                    Status <span class="sort-indicator" aria-hidden="true">{{ sortArrow('status') }}</span>
                  </button>
                </th>
                <th scope="col" class="hidden min-w-[8rem] lg:table-cell" :aria-sort="sortState('profile')">
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary"
                    @click="sortBy('profile')"
                  >
                    Profile <span class="sort-indicator" aria-hidden="true">{{ sortArrow('profile') }}</span>
                  </button>
                </th>
                <th
                  scope="col"
                  class="hidden min-w-[7rem] whitespace-nowrap md:table-cell"
                  :aria-sort="sortState('detected')"
                >
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary"
                    @click="sortBy('detected')"
                  >
                    Last detect
                    <span class="sort-indicator" aria-hidden="true">{{ sortArrow('detected') }}</span>
                  </button>
                </th>
                <th scope="col" class="hidden min-w-[6rem] md:table-cell" :aria-sort="sortState('updated')">
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 font-bold tracking-[0.04em] text-base-content/50 uppercase hover:text-primary"
                    @click="sortBy('updated')"
                  >
                    Updated <span class="sort-indicator" aria-hidden="true">{{ sortArrow('updated') }}</span>
                  </button>
                </th>
                <th scope="col" class="hidden min-w-[10rem] xl:table-cell">Source</th>
                <th scope="col" class="w-[8.5rem] text-right">Actions</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-base-300/55">
              <tr v-for="s in paged" :key="s.slug">
                <td v-if="bulkStage" class="bulk-check-col w-10 pr-0">
                  <input
                    type="checkbox"
                    class="checkbox checkbox-sm"
                    :checked="selectedIds.has(s.id)"
                    :disabled="bulkRunning || !selectableIds.has(s.id)"
                    :aria-label="`Select ${serviceDisplayName(s)} for bulk check`"
                    @change="toggleSelected(s.id)"
                  />
                </td>
                <td class="service-col">
                  <div class="min-w-0">
                    <NuxtLink
                      :to="detailLink(s)"
                      class="font-semibold leading-snug text-base-content hover:text-primary"
                    >
                      {{ serviceDisplayName(s) }}
                      <span v-if="s.region" class="suggestion-code ml-1">{{ s.region }}</span>
                    </NuxtLink>
                    <NuxtLink
                      :to="`/${s.slug}`"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="mt-0.5 flex w-fit max-w-full items-center gap-1 font-mono text-[11px] text-base-content/40 transition-colors hover:text-primary hover:underline"
                      :title="`Open /${s.slug} in a new tab`"
                    >
                      <span class="truncate">/{{ s.slug }}</span>
                      <AppIcon name="external" class="size-3 shrink-0" />
                    </NuxtLink>
                    <div class="mt-1 flex flex-wrap items-center gap-1">
                      <span v-if="s.kind === 'monitor'" class="badge badge-soft badge-info badge-xs">
                        Monitor
                      </span>
                      <span v-if="s.pinned" class="badge badge-primary badge-xs gap-1">
                        <AppIcon name="pin" class="size-2.5" />
                        Pinned
                      </span>
                      <span
                        v-if="bulkRowItem(s)"
                        class="badge badge-soft badge-xs gap-1"
                        :class="bulkRowClass(bulkRowItem(s)?.outcome)"
                        :title="bulkRowItem(s)?.error || ''"
                      >
                        <span
                          v-if="bulkRowItem(s)?.outcome === 'pending'"
                          class="loading loading-spinner loading-[10px]"
                          aria-hidden="true"
                        />
                        {{ bulkRowLabel(bulkRowItem(s)?.outcome) }}
                      </span>
                      <span
                        v-if="s.ownerId && canManageServices"
                        class="badge badge-soft badge-secondary badge-xs"
                        :title="s.ownerEmail"
                      >
                        {{
                          s.status === 'proposed'
                            ? `suggested by ${s.ownerName}`
                            : `added by ${s.ownerName}`
                        }}
                      </span>
                    </div>
                  </div>
                </td>
                <td>
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span
                      class="badge badge-soft badge-sm capitalize"
                      :class="serviceStatusClass(s.status, s.active)"
                    >
                      {{ serviceStatusLabel(s.status, s.active) }}
                    </span>
                    <span
                      v-if="s.state"
                      class="badge badge-soft badge-xs gap-1"
                      :class="statusMeta(s.state).cls"
                    >
                      <span class="badge-dot" />{{ statusMeta(s.state).label }}
                    </span>
                    <span v-if="s.paused" class="badge badge-soft badge-secondary badge-xs">Paused</span>
                    <span
                      v-if="s.visibility === 'private'"
                      class="badge badge-soft badge-secondary badge-xs"
                      title="Only you and the staff can see it"
                    >
                      Private
                    </span>
                  </div>
                </td>
                <td class="hidden lg:table-cell">
                  <span v-if="s.kind === 'monitor'" class="text-xs text-base-content/40">
                    user check
                  </span>
                  <span v-else class="font-mono text-[11px] text-base-content/55">
                    {{ s.profile || 'none' }}
                  </span>
                </td>
                <td class="hidden whitespace-nowrap text-xs text-base-content/55 md:table-cell">
                  <span v-if="s.lastDetectedAt" :title="formatLocal(s.lastDetectedAt)">
                    <LiveAgo :at="s.lastDetectedAt" />
                  </span>
                  <span v-else class="text-base-content/35" aria-label="Never detected">—</span>
                </td>
                <td class="hidden whitespace-nowrap text-xs text-base-content/55 md:table-cell">
                  <span :title="formatLocal(s.updatedAt)"><LiveAgo :at="s.updatedAt" /></span>
                </td>
                <td class="hidden max-w-[12rem] xl:table-cell">
                  <a
                    v-if="s.url"
                    :href="s.url"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="inline-flex max-w-full items-center gap-1 text-xs font-medium text-primary hover:underline"
                  >
                    <span class="truncate">{{ adminHost(s.url) }}</span>
                  </a>
                  <span v-else class="text-xs text-base-content/35">no url</span>
                </td>
                <td>
                  <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
                    <ServiceActions
                      :service="s"
                      :can-edit="canManageServices || ownsService(s)"
                      :can-manage="canManageServices"
                      :can-remove="canRemove(s)"
                      :can-purge="canPurge(s)"
                      :retrying="retrying === s.slug"
                      :rejecting="rejecting === s.slug"
                      :pausing="pausing === s.slug"
                      :can-pin="canPin(s)"
                      :pinning="pinBusy === s.slug"
                      @edit="editing = s"
                      @pin="togglePin(s)"
                      @pause="togglePolling(s)"
                      @publish="editing = { ...s, status: 'published' }"
                      @reject="rejectService(s)"
                      @retry="retryDetection(s)"
                      @restore="restore(s)"
                      @remove="removing = s"
                      @purge="purging = s"
                    />
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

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
            >
              {{ currentPage }} / {{ pageCount }}
            </span>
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
    </div>

    <ServiceEditor
      v-if="editing"
      :slug="editing.slug"
      :preset-status="editing.status"
      @close="editing = null"
      @saved="onSaved"
    />

    <ConfirmDialog
      v-if="removing"
      heading="Delete service"
      :message="removalMessage(removing)"
      confirm-label="Delete"
      :busy="removeBusy"
      :error="removeError"
      @cancel="removing = null"
      @confirm="confirmRemove"
    />

    <ConfirmDialog
      v-if="purging"
      heading="Force delete"
      :message="purgeMessage(purging)"
      confirm-label="Force delete"
      :busy="purgeBusy"
      :error="purgeError"
      @cancel="purging = null"
      @confirm="confirmPurge"
    />
    </div>
  </ClientOnly>
</template>

<script setup lang="ts">
import type { AdminService, VendorDetail } from '~/types/api'

const { user, loaded, canManageServices, isAdmin } = useAuth()

const route = useRoute()
const router = useRouter()
const slug = computed(() => String(route.params.vendor ?? ''))

const { data: vendor, error, refresh } = await useFetch<VendorDetail>(
  () => `/api/v1/vendors/${slug.value}`,
)

// A repeat visit can be served from the service worker's saved copy. It is
// always marked stale, so the page asks the public API for the current status
// straight away and never presents the saved copy as live.
const { online, stale: savedCopy, cachedAt: savedAt } = usePwa()
const revalidatingSaved = ref(false)
const savedRefreshFailed = ref(false)

async function refreshSavedCopy() {
  if (revalidatingSaved.value) return
  revalidatingSaved.value = true
  savedRefreshFailed.value = false
  try {
    const fresh = await $fetch<VendorDetail>(`/api/v1/vendors/${slug.value}`, {
      headers: { 'cache-control': 'no-cache' },
    })
    vendor.value = fresh
    savedCopy.value = false
  } catch {
    savedRefreshFailed.value = true
  } finally {
    revalidatingSaved.value = false
  }
}

onMounted(() => {
  const marker = document.querySelector('meta[name="dr-sw-cache"]')
  if (marker?.getAttribute('content') === 'stale') {
    savedCopy.value = true
    savedAt.value =
      document.querySelector('meta[name="dr-sw-cached-at"]')?.getAttribute('content') ?? ''
  }
  if (savedCopy.value) void refreshSavedCopy()
})

watch(online, (value) => {
  if (value && savedCopy.value && savedRefreshFailed.value) void refreshSavedCopy()
})

// A service that does not exist is a real 404, so links and search engines see
// the right answer. A group can be opened from its short form for the same
// reason, but only after no service claims the slug. Anything else, such as the
// API restarting, stays on this page with a note: that is not the visitor's
// fault and it is usually brief.
if (error.value?.statusCode === 404) {
  let hasGroup = false
  try {
    const res = await $fetch<{ group: unknown }>(`/api/v1/groups/${slug.value}`)
    hasGroup = Boolean(res?.group)
  } catch {
    hasGroup = false
  }
  if (hasGroup) {
    await navigateTo(
      { path: `/groups/${slug.value}`, query: route.query, hash: route.hash },
      { redirectCode: 301 },
    )
  } else {
    throw createError({ statusCode: 404, statusMessage: 'Service not found', fatal: true })
  }
}

const isMonitor = computed(() => vendor.value?.kind === 'monitor')

/* ---------- Live updates ---------- */

// A poll of this service is one row in the feed. The detail is read again a
// moment later so the components, incidents and summary all come from the same
// stored state, and a burst of polls costs one read.
const liveRefresh = ref<ReturnType<typeof setTimeout> | undefined>(undefined)
const refreshingLive = ref(false)

async function refreshDetail() {
  if (refreshingLive.value) return
  refreshingLive.value = true
  try {
    await refresh()
    if (!error.value) savedCopy.value = false
  } finally {
    refreshingLive.value = false
  }
}

const { connected: liveConnected } = useLiveFeed((event) => {
  if (event.type === 'vendor' && event.slug === slug.value) {
    clearTimeout(liveRefresh.value)
    liveRefresh.value = setTimeout(() => {
      liveRefresh.value = undefined
      void refreshDetail()
    }, 700)
    return
  }
  if (event.type === 'resync') void refreshDetail()
})

onBeforeUnmount(() => clearTimeout(liveRefresh.value))

// The public payload does not carry an owner id, so a signed-in owner asks for
// their own management row. It says whether the check URLs are theirs to see and
// which actions the page may offer them.
const ownerId = ref<number | undefined>(undefined)
const ownsVendor = ref(false)
// The profile that reads the page is staff information, so it comes from the
// management row rather than the public vendor payload. That row is already
// asked for to find the owner, and it is only answered for staff or the owner.
const serviceProfile = ref('')
watch(
  [loaded, user],
  async () => {
    ownerId.value = undefined
    ownsVendor.value = false
    serviceProfile.value = ''
    if (!loaded.value || !user.value || !vendor.value) return
    try {
      const res = await $fetch<{ service: AdminService }>(
        `/api/v1/services/${slug.value}`,
      )
      if (canManageServices.value) serviceProfile.value = res.service.profile
      if (res.service.ownerId === user.value.id) {
        ownerId.value = res.service.ownerId
        ownsVendor.value = true
      }
    } catch {
      // Not the owner, or the row is not visible to this account.
    }
  },
  { immediate: true },
)

const openIncidents = computed(() =>
  (vendor.value?.incidents ?? []).filter((incident) => !incident.resolvedAt),
)
const latestOpenIncident = computed(() => openIncidents.value[0] ?? null)

const region = computed(() => (vendor.value ? serviceRegionCode(vendor.value) : ''))
const displayName = computed(() =>
  vendor.value ? serviceDisplayName(vendor.value) : '',
)

// The stats row says what the header does not: how the components divide, and
// when the page was last read. The header already carries the total and the
// status, so neither is repeated here.
const componentList = computed(() => vendor.value?.componentsList ?? [])
const componentTotal = computed(
  () => componentList.value.length || vendor.value?.components || 0,
)
const operationalCount = computed(
  () => componentList.value.filter((component) => component.status === 'ok').length,
)
const maintenanceCount = computed(
  () => componentList.value.filter((component) => component.status === 'maintenance').length,
)
const degradedCount = computed(() =>
  Math.max(0, componentTotal.value - operationalCount.value - maintenanceCount.value),
)
const componentBreakdown = computed(() => {
  const parts: string[] = []
  if (degradedCount.value) parts.push(`${degradedCount.value} degraded`)
  if (maintenanceCount.value) parts.push(`${maintenanceCount.value} maintenance`)
  if (!parts.length) parts.push('All components operational')
  return parts.join(' · ')
})

const pollMinutes = computed(() => {
  const seconds = vendor.value?.pollIntervalSeconds ?? 900
  return Math.max(1, Math.round(seconds / 60))
})
const pollNote = computed(() => {
  if (vendor.value?.paused) return isMonitor.value ? 'Checks paused' : 'Polling paused'
  if (isMonitor.value) return `Every ${pollMinutes.value} min`
  return 'Every 15 min, 5 min during an incident'
})

// The source is shown the way a person says it: the protocol is what the link
// carries, not what the label has to repeat.
const sourceLabel = computed(() => {
  const raw = vendor.value?.url ?? ''
  if (!raw) return ''
  try {
    const parsed = new URL(raw)
    return parsed.host + (parsed.pathname === '/' ? '' : parsed.pathname)
  } catch {
    return raw.replace(/^https?:\/\//i, '').replace(/\/+$/, '')
  }
})

function showIncidents() {
  void router.replace({ query: { ...route.query, tab: 'incidents' } })
}

const editing = ref(false)

// The detail page carries the occasional actions, so the edit sheet is only the
// fields and Save.
const canEdit = computed(() => canManageServices.value || ownsVendor.value)
const canPause = computed(() => {
  const current = vendor.value
  if (!current) return false
  return current.kind === 'monitor' ? canEdit.value : canManageServices.value
})
const canPin = computed(() => isAdmin.value && Boolean(vendor.value))
const canRemove = computed(() => {
  const current = vendor.value
  if (!current) return false
  return current.kind === 'monitor'
    ? canEdit.value
    : ownsVendor.value || isAdmin.value
})
const pauseLabel = computed(() => (isMonitor.value ? 'checks' : 'polling'))
const removeMessage = computed(() => {
  const current = vendor.value
  if (!current) return ''
  const name = serviceDisplayName(current)
  return current.kind === 'monitor'
    ? `${name} is taken off the site and stops being checked. Its history is kept.`
    : `${name} is taken off the site and stops being polled. Its history is kept.`
})

const pausing = ref(false)
const pinning = ref(false)
const pauseError = ref('')
const pinError = ref('')
const removing = ref(false)
const removeBusy = ref(false)
const removeError = ref('')

async function togglePolling() {
  if (!vendor.value) return

  pausing.value = true
  pauseError.value = ''
  try {
    await $fetch(`/api/v1/services/${slug.value}`, {
      method: 'PATCH',
      body: { paused: !vendor.value.paused },
    })
    await refresh()
  } catch (err) {
    pauseError.value = apiError(err, 'Could not change polling.')
  } finally {
    pausing.value = false
  }
}

async function togglePin() {
  if (!vendor.value) return

  pinning.value = true
  pinError.value = ''
  try {
    await $fetch(`/api/v1/services/${slug.value}/pin`, {
      method: 'POST',
      body: { pinned: !vendor.value.pinned },
    })
    await refresh()
  } catch (err) {
    pinError.value = apiError(err, 'Could not change the pin.')
  } finally {
    pinning.value = false
  }
}

async function confirmRemove() {
  if (!vendor.value) return

  removeBusy.value = true
  removeError.value = ''
  try {
    await $fetch(`/api/v1/services/${slug.value}`, { method: 'DELETE' })
    removing.value = false
    await navigateTo(isMonitor.value ? '/monitors' : '/services')
  } catch (err) {
    removeError.value = apiError(err, 'Could not remove the service.')
  } finally {
    removeBusy.value = false
  }
}

async function onSaved(service: AdminService) {
  editing.value = false
  // A corrected address is where the page answers from now on.
  if (service.slug !== vendor.value?.slug) {
    await navigateTo(`/${service.slug}`)
    return
  }
  await refresh()
}

useHead({ titleTemplate: null })

if (vendor.value) {
  // The heading draws the name and region as two pieces. A description or a card
  // has room for the pair; the browser tab keeps the name alone.
  const name = serviceFullName(vendor.value)
  const plainName = serviceDisplayName(vendor.value)
  const paused = Boolean(vendor.value.paused)
  const monitor = vendor.value.kind === 'monitor'
  if (monitor) {
    useSeoMeta({
      title: paused ? `${name} status: checks paused` : `${name} status: user-monitored checks`,
      description: paused
        ? `The last known ${name} status from a user-run HTTP monitor before checks were paused. It may be out of date.`
        : `Live status of ${name} from its public monitor, with component states and recent changes.`,
      ogTitle: paused ? `${name} status: checks paused` : `${name} status: user-monitored checks`,
      ogDescription: paused
        ? `Last known status from a user-run HTTP monitor before checks were paused.`
        : `Live status from ${name}'s public monitor.`,
      ogType: 'website',
    })
    defineOgImage(
      'Card.takumi',
      {
        eyebrow: 'User monitor',
        name,
        description: paused
          ? 'Last known status and components from a user-run HTTP monitor. Checks are paused, so this may be out of date.'
          : 'Status, components and recent changes from its public monitor.',
        address: `downradar.info/${vendor.value.slug}`,
      },
      { alt: `${name} monitor on DownRadar` },
    )
  } else {
    useSeoMeta({
      title: paused ? `${plainName} status: polling paused` : `Is ${plainName} down right now?`,
      description: paused
        ? `The last known ${name} status, taken from the official status page before polling was paused. It may be out of date.`
        : `Live ${name} status and recent incidents, taken from the official status page. Check whether ${name} is down right now.`,
      ogTitle: paused ? `${plainName} status: polling paused` : `Is ${plainName} down right now?`,
      ogDescription: paused
        ? `Last known status of ${name}, straight from the official status page before polling was paused.`
        : `Live status of ${name}, straight from the official status page.`,
      ogType: 'website',
    })
    defineOgImage(
      'Card.takumi',
      {
        eyebrow: 'Service status',
        name,
        description: paused
          ? 'Last known status, components and recent incidents. Polling is paused, so this may be out of date.'
          : 'Live status, components and recent incidents, straight from the official status page.',
        address: vendor.value.url || `downradar.info/${vendor.value.slug}`,
      },
      { alt: `${plainName} status on DownRadar` },
    )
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
            <li v-if="vendor?.group">
              <NuxtLink
                :to="`/groups/${vendor.group.slug}`"
                class="transition-colors hover:text-primary"
              >
                {{ vendor.group.name }}
              </NuxtLink>
            </li>
            <li v-else>
              <NuxtLink to="/services" class="transition-colors hover:text-primary">
                Services
              </NuxtLink>
            </li>
            <li class="text-base-content/20">
              <AppIcon name="chevron-right" class="size-3.5" />
            </li>
            <li aria-current="page" class="font-medium text-base-content/70">
              {{ vendor ? serviceDisplayName(vendor) : 'Service' }}
            </li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-6 pb-16 sm:px-6 lg:px-8">
      <AlertBox v-if="error" tone="error" title="Service unavailable">
        This service could not be loaded right now. The API may be restarting.
      </AlertBox>

      <template v-else-if="vendor">
        <AlertBox
          v-if="savedCopy"
          tone="warning"
          role="status"
          title="Saved copy — status may be out of date"
          class="mb-4"
        >
          <template v-if="!online">
            You are offline. This page was saved <LocalTime :at="savedAt || null" /> and shows the last known status, last checked <LiveAgo :at="vendor.lastPolledAt" />.
          </template>
          <template v-else-if="savedRefreshFailed">
            This saved copy from <LocalTime :at="savedAt || null" /> could not be refreshed, so it may be out of date. Last checked <LiveAgo :at="vendor.lastPolledAt" />.
            <button
              type="button"
              class="link ml-1 font-semibold"
              :disabled="revalidatingSaved"
              @click="refreshSavedCopy"
            >Try again</button>
          </template>
          <template v-else>
            Showing the copy saved <LocalTime :at="savedAt || null" />. Checking for the latest status…
          </template>
        </AlertBox>

        <!-- The logo sits above the title on a narrow screen and beside it from sm
             up, so the name keeps the width it needs on a phone. -->
        <header class="flex flex-col gap-5 lg:flex-row lg:items-start lg:justify-between">
          <div class="min-w-0">
            <div class="flex flex-col gap-3.5 sm:flex-row sm:items-start sm:gap-4">
              <VendorLogo :src="vendor.logoUrl" :name="displayName" :size="56" />
              <div class="min-w-0 flex-1">
                <h1
                  class="text-[1.85rem] leading-[1.12] font-bold tracking-[-0.03em] sm:text-4xl"
                >
                  {{ displayName }}
                  <span
                    v-if="region"
                    class="ml-1.5 inline-flex items-center rounded-md bg-base-200 px-2 py-0.5 align-middle font-mono text-xs font-semibold text-base-content/55 sm:text-sm"
                  >
                    {{ region }}
                  </span>
                </h1>
                <p
                  class="mt-2 flex flex-col items-start gap-1 text-sm text-base-content/50 sm:flex-row sm:flex-wrap sm:items-center sm:gap-x-2.5 sm:gap-y-1"
                >
                  <template v-if="vendor.group">
                    <span>
                      by
                      <NuxtLink
                        :to="`/groups/${vendor.group.slug}`"
                        class="font-medium text-base-content/75 hover:text-primary"
                      >
                        {{ vendor.group.name }}
                      </NuxtLink>
                    </span>
                    <span
                      v-if="!isMonitor && (sourceLabel || serviceProfile)"
                      class="hidden size-1 rounded-full bg-base-content/20 sm:inline-block"
                    />
                  </template>
                  <template v-else-if="isMonitor">
                    <span>User monitor</span>
                  </template>
                  <template v-else-if="vendor.category">
                    <span class="capitalize">{{ vendor.category }}</span>
                    <span
                      v-if="sourceLabel || serviceProfile"
                      class="hidden size-1 rounded-full bg-base-content/20 sm:inline-block"
                    />
                  </template>
                  <template v-if="sourceLabel && !isMonitor">
                    <span>
                      Source:
                      <a
                        :href="vendor.url"
                        target="_blank"
                        rel="noopener noreferrer"
                        class="inline-flex items-center gap-1 font-medium text-base-content/70 hover:text-primary"
                      >
                        {{ sourceLabel }}
                      </a>
                    </span>
                    <span
                      v-if="serviceProfile"
                      class="hidden size-1 rounded-full bg-base-content/20 sm:inline-block"
                    />
                  </template>
                  <template v-if="serviceProfile && !isMonitor">
                    <span>
                      Profile:
                      <span class="font-medium text-base-content/70">{{ serviceProfile }}</span>
                    </span>
                  </template>
                </p>
              </div>
            </div>
          </div>

          <div
            class="flex w-full flex-wrap items-center justify-between gap-2.5 sm:w-auto sm:justify-start lg:justify-end lg:pt-1"
          >
            <StatusBadge
              :status="vendor.status"
              :detail="statusBadgeDetail(vendor)"
              class="badge-lg detail-header-badge"
            />
            <div class="flex items-center gap-2.5">
              <NuxtLink
                :to="`/alerts/${vendor.slug}#email`"
                class="btn btn-primary btn-sm h-10 gap-1.5 px-4"
                :title="`Choose how to be alerted about ${serviceFullName(vendor)}`"
              >
                <AppIcon name="bell" class="size-4" />
                <span>Get alerts</span>
              </NuxtLink>
              <ClientOnly>
                <DetailMenu
                  :name="displayName"
                  :paused="Boolean(vendor.paused)"
                  :pinned="Boolean(vendor.pinned)"
                  :can-edit="canEdit"
                  :can-pause="canPause"
                  :can-pin="canPin"
                  :can-remove="canRemove"
                  :pause-label="pauseLabel"
                  :pausing="pausing"
                  :pinning="pinning"
                  @edit="editing = true"
                  @pause="togglePolling"
                  @pin="togglePin"
                  @remove="removing = true"
                />
              </ClientOnly>
            </div>
          </div>
        </header>

        <AlertBox v-if="pauseError || pinError" tone="error" title="Could not change this service" class="mt-4">
          {{ pauseError || pinError }}
        </AlertBox>

        <AlertBox
          v-if="vendor.paused"
          tone="warning"
          role="status"
          :title="isMonitor ? 'Checks are paused' : 'Polling is paused'"
          class="mt-5"
        >
          <template v-if="isMonitor">
            The status below is the last known state and may be out of date.
          </template>
          <template v-else>
            The status below is the last known state and may be out of date.
          </template>
        </AlertBox>

        <AlertBox
          v-if="statusEvidenceNote(vendor)"
          tone="warning"
          role="status"
          title="Status scope"
          class="mt-5"
        >
          {{ statusEvidenceNote(vendor) }}
          <template v-if="vendor.scope?.groups?.length">
            Affected components are in {{ vendor.scope.groups.join(', ') }}.
          </template>
        </AlertBox>

        <div
          v-if="latestOpenIncident"
          class="detail-banner mt-6 flex flex-col gap-4 rounded-2xl p-4 sm:flex-row sm:items-center sm:p-5"
          role="status"
        >
          <span
            class="grid size-10 shrink-0 place-items-center rounded-xl bg-warn-soft text-warn-strong"
          >
            <AppIcon name="alert-triangle" class="size-5" />
          </span>
          <div class="min-w-0 flex-1">
            <div
              class="flex flex-wrap items-center gap-2 text-[10px] font-bold tracking-[0.1em] uppercase text-warn-strong"
            >
              <span>{{ openIncidents.length > 1 ? `${openIncidents.length} active incidents` : 'Active incident' }}</span>
              <span class="size-1 rounded-full bg-current opacity-40" />
              <span>{{ incidentStatusLabel(latestOpenIncident.status) }}</span>
              <span class="size-1 rounded-full bg-current opacity-40" />
              <span class="normal-case tracking-normal text-base-content/45">
                Started <LiveAgo :at="latestOpenIncident.startedAt" />
              </span>
            </div>
            <h2 class="mt-1.5 text-base leading-snug font-bold tracking-tight text-base-content sm:text-lg">
              {{ latestOpenIncident.name }}
            </h2>
            <p v-if="latestOpenIncident.impact" class="mt-1 text-sm leading-relaxed text-base-content/55">
              Impact: {{ latestOpenIncident.impact }}
            </p>
          </div>
          <a
            v-if="latestOpenIncident.url"
            :href="latestOpenIncident.url"
            target="_blank"
            rel="noopener noreferrer"
            class="btn btn-outline btn-sm h-9 shrink-0 gap-1.5 border-warning/30 bg-base-100/65 text-warn-strong hover:bg-warning/10"
          >
            View incident
          </a>
          <button
            v-else
            type="button"
            class="btn btn-outline btn-sm h-9 shrink-0 gap-1.5 border-warning/30 bg-base-100/65 text-warn-strong hover:bg-warning/10"
            @click="showIncidents"
          >
            View incident
          </button>
        </div>

        <section
          class="mt-5 grid overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm sm:grid-cols-3"
          aria-label="Service summary"
        >
          <div class="border-b border-base-300/70 px-5 py-4 sm:border-r sm:border-b-0">
            <div
              class="flex items-center gap-1.5 text-[10px] font-bold tracking-[0.1em] uppercase text-base-content/40"
            >
              <AppIcon
                name="alert-triangle"
                class="size-3.5"
                :class="openIncidents.length ? 'text-warn-strong' : 'text-base-content/45'"
              />
              Active incidents
            </div>
            <div class="mt-1 text-2xl font-bold tracking-tight">{{ openIncidents.length }}</div>
            <div class="mt-0.5 text-xs" :class="openIncidents.length ? 'text-warn-strong' : 'text-base-content/45'">
              <template v-if="latestOpenIncident">
                {{ incidentStatusLabel(latestOpenIncident.status) }} <LiveAgo :at="latestOpenIncident.startedAt" />
              </template>
              <template v-else>Nothing is open</template>
            </div>
          </div>
          <div class="border-b border-base-300/70 px-5 py-4 sm:border-r sm:border-b-0">
            <div
              class="flex items-center gap-1.5 text-[10px] font-bold tracking-[0.1em] uppercase text-base-content/40"
            >
              <AppIcon name="server" class="size-3.5 text-base-content/45" />Components
            </div>
            <div class="mt-1 text-2xl font-bold tracking-tight">
              {{ operationalCount }}
              <span class="text-base font-semibold text-base-content/30">/ {{ componentTotal }}</span>
            </div>
            <div
              class="mt-0.5 text-xs"
              :class="degradedCount ? 'text-warn-strong' : 'text-base-content/45'"
            >
              {{ componentBreakdown }}
            </div>
          </div>
          <div class="px-5 py-4">
            <div
              class="flex items-center gap-1.5 text-[10px] font-bold tracking-[0.1em] uppercase text-base-content/40"
            >
              <AppIcon name="refresh" class="size-3.5 text-primary" />Last checked
            </div>
            <div class="mt-1 text-2xl font-bold tracking-tight">
              <LiveAgo :at="vendor.lastPolledAt" />
            </div>
            <div class="mt-0.5 flex items-center justify-between gap-2 text-xs text-base-content/45">
              <span>{{ pollNote }}</span>
              <span
                v-if="liveConnected && !savedCopy"
                class="inline-flex shrink-0 items-center gap-1 text-[11px] font-semibold text-success"
                title="New poll results appear here as they arrive"
              >
                Live
              </span>
              <!-- The page follows polls over the live feed; a dropped socket
                   reconnects on its own and re-reads this service once it is
                   back, so there is no manual refresh to press here. -->
            </div>
          </div>
        </section>

        <VendorStatus :vendor="vendor" :owner-id="ownerId" />

        <ClientOnly>
          <ServiceEditor
            v-if="editing && canEdit"
            :slug="vendor.slug"
            @close="editing = false"
            @saved="onSaved"
          />
        </ClientOnly>

        <ClientOnly>
          <ConfirmDialog
            v-if="removing"
            heading="Delete this service?"
            :message="removeMessage"
            confirm-label="Delete"
            :busy="removeBusy"
            :error="removeError"
            @cancel="removing = false"
            @confirm="confirmRemove"
          />
        </ClientOnly>
      </template>

      <div v-else class="flex items-center justify-center gap-3 py-16 opacity-70">
        <span class="loading loading-spinner" />
        <span>Loading…</span>
      </div>
    </div>
  </div>
</template>

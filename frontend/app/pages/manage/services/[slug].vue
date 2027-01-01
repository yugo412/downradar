<script setup lang="ts">
import type { AdminService, VendorDetail } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

const { user, canManageServices, isAdmin } = useAuth()
const now = useNow()

const route = useRoute()
const slug = computed(() => String(route.params.slug ?? ''))

const {
  data: meta,
  error: metaError,
  refresh: refreshMeta,
} = await useFetch<{
  service: AdminService
}>(() => `/api/v1/services/${slug.value}`)

// A slug nobody owns and the staff cannot see is a real 404, not an empty
// management page with an error strip on it.
if (metaError.value?.statusCode === 404) {
  throw createError({ statusCode: 404, statusMessage: 'Service not found', fatal: true })
}

// The row is the page. What the vendor reports is only there once it is polled,
// so this call is allowed to answer 404: a suggestion, or a vendor that no
// profile could read, has nothing to show but its row and its fetch log.
const { data: detail, refresh: refreshDetail } = useFetch<VendorDetail>(
  () => `/api/v1/services/${slug.value}/status`,
)

// Editing is the owner's and the staff's, and it is the same form either way.
const ownsService = computed(() =>
  Boolean(meta.value?.service.ownerId && meta.value.service.ownerId === user.value?.id),
)
const canEdit = computed(() => canManageServices.value || ownsService.value)
const isMonitor = computed(() => meta.value?.service.kind === 'monitor')
const pendingFirstCheck = computed(() => route.query.created === 'monitor' && isMonitor.value)
const createdAlertOutcome = computed(() =>
  route.query.created === 'monitor' ? String(route.query.alert ?? '') : '',
)
const createdAlertLimit = computed(() => {
  const raw = Number(route.query.limit)
  return Number.isFinite(raw) && raw > 0 ? raw : null
})
const monitorAlertState = computed(() => meta.value?.service.alert?.state ?? 'none')
const nextCheck = computed(() => {
  const current = meta.value?.service
  if (!current?.nextPollAt || current.paused || !current.active) return ''
  if (new Date(current.nextPollAt).getTime() <= now.value) return 'due now'
  return timeUntil(current.nextPollAt, now.value)
})

const canPause = computed(() => {
  const current = meta.value?.service
  if (!current || !current.active) return false
  if (current.kind === 'monitor') return canEdit.value && current.status === 'published'
  return (
    canManageServices.value && (current.status === 'published' || current.status === 'no_match')
  )
})

const pauseLabel = computed(() => {
  const current = meta.value?.service
  if (!current) return ''
  if (current.kind === 'monitor') return 'checks'
  return current.status === 'no_match' ? 'detection' : 'polling'
})

const canPin = computed(() => {
  const current = meta.value?.service
  if (!current) return false
  return (
    isAdmin.value &&
    current.active &&
    current.status === 'published' &&
    (current.kind !== 'monitor' || current.visibility === 'public')
  )
})

const canRemove = computed(() => {
  const current = meta.value?.service
  if (!current) return false
  if (current.kind === 'monitor') {
    return current.active && (canManageServices.value || ownsService.value)
  }
  if (current.status === 'proposed') return ownsService.value || canManageServices.value
  return current.active && (ownsService.value || isAdmin.value)
})

const removeMessage = computed(() => {
  const current = meta.value?.service
  if (!current) return ''
  const name = serviceDisplayName(current)
  if (current.kind === 'monitor') {
    return `${name} is taken off the site and stops being checked. Its history is kept.`
  }
  if (current.status === 'proposed') {
    return `${name} was only a suggestion, so it is deleted for good. Nothing else is affected.`
  }
  return `${name} is taken off the site and stops being polled. Its history is kept, and it can be restored from the Removed filter.`
})

// The row carries the name, so the title can only be filled in once it has
// arrived. Until then the page says what it is rather than leaving the tag empty.
useSeoMeta({
  title: () => (meta.value?.service ? serviceDisplayName(meta.value.service) : 'Service'),
  robots: 'noindex, nofollow',
})

const editing = ref(false)
const pauseBusy = ref(false)
const pauseError = ref('')
const pinning = ref(false)
const pinError = ref('')
const removing = ref(false)
const removeBusy = ref(false)
const removeError = ref('')

async function togglePolling() {
  if (!meta.value) return

  pauseBusy.value = true
  pauseError.value = ''
  try {
    await $fetch(`/api/v1/services/${slug.value}`, {
      method: 'PATCH',
      body: { paused: !meta.value.service.paused },
    })
    await Promise.all([refreshMeta(), refreshDetail()])
  } catch (err) {
    pauseError.value = apiError(err, 'Could not change polling.')
  } finally {
    pauseBusy.value = false
  }
}

async function togglePin() {
  if (!meta.value) return

  pinning.value = true
  pinError.value = ''
  try {
    await $fetch(`/api/v1/services/${slug.value}/pin`, {
      method: 'POST',
      body: { pinned: !meta.value.service.pinned },
    })
    await Promise.all([refreshMeta(), refreshDetail()])
  } catch (err) {
    pinError.value = apiError(err, 'Could not change the pin.')
  } finally {
    pinning.value = false
  }
}

async function onSaved(service: AdminService) {
  editing.value = false
  // A corrected address is where the row answers from now on.
  if (service.slug !== slug.value) {
    await navigateTo(`/manage/services/${service.slug}`)
    return
  }
  await Promise.all([refreshMeta(), refreshDetail()])
}

async function confirmRemove() {
  if (!meta.value) return

  removeBusy.value = true
  removeError.value = ''
  try {
    await $fetch(`/api/v1/services/${slug.value}`, { method: 'DELETE' })
    removing.value = false
    await navigateTo(isMonitor.value ? '/monitors' : '/manage/services')
  } catch (err) {
    removeError.value = apiError(err, 'Could not remove the service.')
  } finally {
    removeBusy.value = false
  }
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
              <li>
                <NuxtLink
                  :to="isMonitor ? '/monitors' : '/manage/services'"
                  class="transition-colors hover:text-primary"
                >
                  {{ isMonitor ? 'Monitors' : 'Services' }}
                </NuxtLink>
              </li>
              <template v-if="meta?.service.groupName && meta.service.groupSlug">
                <li class="text-base-content/20">
                  <AppIcon name="chevron-right" class="size-3.5" />
                </li>
                <li>
                  <NuxtLink
                    :to="`/groups/${meta.service.groupSlug}`"
                    class="transition-colors hover:text-primary"
                  >
                    {{ meta.service.groupName }}
                  </NuxtLink>
                </li>
              </template>
              <li class="text-base-content/20">
                <AppIcon name="chevron-right" class="size-3.5" />
              </li>
              <li aria-current="page" class="font-medium text-base-content/70">
                {{ meta?.service ? serviceDisplayName(meta.service) : 'Service' }}
              </li>
            </ul>
          </nav>
        </div>
      </div>

      <div class="mx-auto max-w-7xl px-4 pt-6 pb-16 sm:px-6 lg:px-8">
        <AlertBox v-if="metaError" tone="error" title="Could not load this service">
          It may belong to somebody else.
        </AlertBox>

        <template v-else-if="meta">
          <header class="flex flex-col gap-5 lg:flex-row lg:items-start lg:justify-between">
            <div class="flex min-w-0 flex-col gap-3.5 sm:flex-row sm:items-start sm:gap-4">
              <VendorLogo
                :src="meta.service.logoUrl"
                :name="serviceDisplayName(meta.service)"
                :size="56"
              />
              <div class="min-w-0">
                <h1 class="text-[1.85rem] leading-[1.12] font-bold tracking-[-0.03em] sm:text-4xl">
                  {{ serviceDisplayName(meta.service) }}
                  <span
                    v-if="serviceRegionCode(meta.service)"
                    class="ml-1.5 inline-flex items-center rounded-md bg-base-200 px-2 py-0.5 align-middle font-mono text-xs font-semibold text-base-content/55 sm:text-sm"
                  >
                    {{ serviceRegionCode(meta.service) }}
                  </span>
                </h1>
                <div
                  class="mt-2 flex flex-wrap items-center gap-x-2.5 gap-y-1.5 text-sm text-base-content/50"
                >
                  <span v-if="meta.service.groupName && meta.service.groupSlug">
                    by
                    <NuxtLink
                      :to="`/groups/${meta.service.groupSlug}`"
                      class="font-medium text-base-content/75 hover:text-primary"
                    >
                      {{ meta.service.groupName }}
                    </NuxtLink>
                  </span>
                  <span v-if="isMonitor" class="badge badge-soft badge-info badge-sm">Monitor</span>
                  <span
                    v-if="meta.service.visibility === 'private'"
                    class="badge badge-soft badge-sm text-base-content/60"
                    title="Only you and the staff can see it"
                  >
                    Private
                  </span>
                  <span
                    v-if="meta.service.paused"
                    class="badge badge-soft badge-warning badge-sm"
                    :title="
                      isMonitor
                        ? 'Scheduled checks are paused; the last known state is kept'
                        : meta.service.status === 'no_match'
                          ? 'Detection is paused; the page is not checked for a profile'
                          : 'Scheduled polls are paused; the last known state is kept'
                    "
                  >
                    {{
                      isMonitor
                        ? 'Checks paused'
                        : meta.service.status === 'no_match'
                          ? 'Detection paused'
                          : 'Polling paused'
                    }}
                  </span>
                  <span
                    v-if="meta.service.ownerId && canManageServices"
                    class="text-xs text-base-content/45"
                  >
                    {{
                      meta.service.status === 'proposed'
                        ? `suggested by ${meta.service.ownerName}`
                        : `added by ${meta.service.ownerName}`
                    }}
                  </span>
                  <span v-if="isMonitor" class="text-xs text-base-content/45">
                    {{ monitorCheckCount(meta.service.components) }}
                    <template v-if="meta.service.paused"> &middot; checks paused</template>
                    <template v-else-if="nextCheck"> &middot; next check {{ nextCheck }}</template>
                  </span>
                </div>
              </div>
            </div>
            <div
              class="flex w-full flex-wrap items-center justify-between gap-2.5 sm:w-auto sm:justify-start lg:justify-end lg:pt-1"
            >
              <StatusBadge v-if="detail" :status="detail.status" class="badge-lg detail-header-badge" />
              <span
                v-else
                class="badge badge-soft badge-status badge-lg detail-header-badge whitespace-nowrap"
                :class="serviceStatusClass(meta.service.status, meta.service.active)"
              >
                {{ serviceStatusLabel(meta.service.status, meta.service.active) }}
              </span>
              <div class="flex items-center gap-2">
                <NuxtLink
                  :to="`/${meta.service.slug}`"
                  class="btn btn-outline btn-sm h-10 gap-1.5 border-base-300 bg-base-100 px-3"
                  :title="`Open /${meta.service.slug}`"
                >
                  <AppIcon name="external" class="size-3.5" />
                  <span>Open detail page</span>
                </NuxtLink>
                <ClientOnly>
                  <DetailMenu
                    :name="serviceDisplayName(meta.service)"
                    :paused="meta.service.paused"
                    :pinned="meta.service.pinned"
                    :can-edit="canEdit"
                    :can-pause="canPause"
                    :can-pin="canPin"
                    :can-remove="canRemove"
                    :pause-label="pauseLabel"
                    :pausing="pauseBusy"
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

          <AlertBox
            v-if="pendingFirstCheck"
            tone="info"
            role="status"
            title="First check is pending"
            class="mt-5"
          >
            The next check will set this monitor's status. If the first check fails, we'll tell you
            once.
          </AlertBox>

          <AlertBox
            v-if="createdAlertOutcome === 'created'"
            tone="success"
            role="status"
            title="Alert created"
            class="mt-5"
          >
            We'll email {{ user?.email || 'your account email' }} when
            {{ serviceDisplayName(meta.service) }} goes down.
            <NuxtLink
              :to="`/alerts/${slug}`"
              class="font-semibold text-primary hover:underline"
            >
              Manage alert
            </NuxtLink>
          </AlertBox>
          <AlertBox
            v-else-if="createdAlertOutcome === 'limit'"
            tone="warning"
            role="status"
            title="Monitor created without an alert"
            class="mt-5"
          >
            Monitor created, but no alert was created because your alert limit of
            {{ createdAlertLimit ?? 'the account limit' }} is reached.
            <NuxtLink to="/alerts" class="font-semibold text-primary hover:underline">
              Manage alerts
            </NuxtLink>
          </AlertBox>
          <AlertBox
            v-else-if="createdAlertOutcome === 'none'"
            tone="info"
            role="status"
            title="No alert was created"
            class="mt-5"
          >
            No alert was created. Add one any time.
            <NuxtLink
              :to="`/alerts/${slug}`"
              class="font-semibold text-primary hover:underline"
            >
              Get alerts
            </NuxtLink>
          </AlertBox>

          <div
            v-if="isMonitor && meta.service.active"
            class="mt-5 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-base-300 bg-base-100 px-4 py-3 text-sm"
          >
            <div class="min-w-0">
              <span class="font-semibold text-base-content/70">Alert:</span>{{ ' ' }}
              <span class="text-base-content/60">{{ monitorAlertLine(meta.service.alert) }}</span>
              <span
                v-if="meta.service.paused && monitorAlertState !== 'none'"
                class="mt-1 block text-xs leading-relaxed text-base-content/50"
              >
                Alert saved; checks are paused, so no alerts are sent until you resume.
              </span>
            </div>
            <NuxtLink
              :to="`/alerts/${slug}`"
              class="btn btn-outline btn-sm h-9 shrink-0 border-base-300 bg-base-100"
            >
              {{ monitorAlertState === 'none' ? 'Create alert' : 'Manage alert' }}
            </NuxtLink>
          </div>

          <AlertBox
            v-if="pauseError || pinError"
            tone="error"
            title="Could not change this service"
            class="mt-5"
          >
            {{ pauseError || pinError }}
          </AlertBox>

          <AlertBox
            v-if="meta.service.paused"
            tone="warning"
            role="status"
            :title="isMonitor ? 'Checks are paused' : 'Polling is paused'"
            class="mt-5"
          >
            The status below is the last known state and may be out of date.
          </AlertBox>

          <VendorStatus v-if="detail" :vendor="detail" :owner-id="meta.service.ownerId" />

          <p
            v-else
            class="empty-state mt-6 rounded-2xl px-6 py-12 text-center text-sm text-base-content/50"
          >
            Nothing has been read from this vendor yet.
          </p>

          <FetchLog
            v-if="!detail"
            :slug="slug"
            :owner-id="meta.service.ownerId"
            :monitor="isMonitor"
          />

          <p
            v-if="!detail && !isMonitor && meta.service.url"
            class="mt-8 text-xs text-base-content/45"
          >
            Source:
            <a
              :href="meta.service.url"
              target="_blank"
              rel="noopener noreferrer"
              class="font-medium break-all text-primary hover:underline"
            >
              {{ meta.service.url }}
            </a>
          </p>

          <ServiceEditor v-if="editing" :slug="slug" @close="editing = false" @saved="onSaved" />

          <ConfirmDialog
            v-if="removing"
            :heading="isMonitor ? 'Delete this monitor?' : 'Delete this service?'"
            :message="removeMessage"
            :confirm-label="isMonitor ? 'Delete monitor' : 'Delete'"
            :busy="removeBusy"
            :error="removeError"
            @cancel="removing = false"
            @confirm="confirmRemove"
          />
        </template>

        <div
          v-else
          class="flex items-center justify-center gap-3 py-16 text-sm text-base-content/45"
        >
          <span class="loading loading-spinner" />
          <span>Loading…</span>
        </div>
      </div>
    </div>
  </ClientOnly>
</template>

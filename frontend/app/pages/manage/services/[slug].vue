<script setup lang="ts">
import type { AdminService, VendorDetail } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

const { user, canManageServices, isAdmin } = useAuth()
const now = useNow()

const route = useRoute()
const slug = computed(() => String(route.params.slug ?? ''))

const { data: meta, error: metaError, refresh: refreshMeta } = await useFetch<{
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
const ownsService = computed(
  () => Boolean(meta.value?.service.ownerId && meta.value.service.ownerId === user.value?.id),
)
const canEdit = computed(() => canManageServices.value || ownsService.value)
const isMonitor = computed(() => meta.value?.service.kind === 'monitor')
const pendingFirstCheck = computed(
  () => route.query.created === 'monitor' && isMonitor.value,
)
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
    canManageServices.value &&
    (current.status === 'published' || current.status === 'no_match')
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
  if (current.kind === 'monitor') {
    return `${current.name} is taken off the site and stops being checked. Its history is kept.`
  }
  if (current.status === 'proposed') {
    return `${current.name} was only a suggestion, so it is deleted for good. Nothing else is affected.`
  }
  return `${current.name} is taken off the site and stops being polled. Its history is kept, and it can be restored from the Removed filter.`
})

// The row carries the name, so the title can only be filled in once it has
// arrived. Until then the page says what it is rather than leaving the tag empty.
useSeoMeta({
  title: () => meta.value?.service.name ?? 'Service',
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
  <div class="mx-auto max-w-6xl px-4 py-8">
    <div class="breadcrumbs text-sm" aria-label="Breadcrumb">
      <ul>
        <li>
          <NuxtLink :to="isMonitor ? '/monitors' : '/manage/services'">
            {{ isMonitor ? 'All monitors' : 'Manage services' }}
          </NuxtLink>
        </li>
        <li v-if="meta?.service.groupName && meta.service.groupSlug">
          <NuxtLink :to="`/groups/${meta.service.groupSlug}`">
            {{ meta.service.groupName }}
          </NuxtLink>
        </li>
        <li v-if="meta">{{ meta.service.name }}</li>
      </ul>
    </div>

    <div v-if="metaError" role="alert" class="alert alert-error mt-6">
      <span>This service could not be loaded. It may belong to somebody else.</span>
    </div>

    <template v-else-if="meta">
      <header class="mt-4 mb-8 flex flex-wrap items-start justify-between gap-4">
        <div class="flex items-start gap-4 min-w-0">
          <VendorLogo :src="meta.service.logoUrl" :name="meta.service.name" :size="36" />
          <div class="min-w-0">
            <h1 class="text-2xl font-bold tracking-tight sm:text-3xl">{{ meta.service.name }}</h1>
            <div class="mt-1 flex flex-wrap items-center gap-2 text-sm opacity-70">
              <span v-if="isMonitor" class="badge badge-info badge-sm">Monitor</span>
              <span
                v-if="meta.service.visibility === 'private'"
                class="badge badge-ghost badge-sm"
                title="Only you and the staff can see it"
              >Private</span>
              <span
                v-if="meta.service.paused"
                class="badge badge-warning badge-sm"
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
              <span v-if="meta.service.ownerId && canManageServices" class="badge badge-ghost badge-sm">
                {{ meta.service.status === 'proposed' ? `suggested by ${meta.service.ownerName}` : `added by ${meta.service.ownerName}` }}
              </span>
              <span v-if="isMonitor" class="text-xs">
                {{ monitorCheckCount(meta.service.components) }}
                <template v-if="meta.service.paused"> &middot; checks paused</template>
                <template v-else-if="nextCheck"> &middot; next check {{ nextCheck }}</template>
              </span>
            </div>
          </div>
        </div>
        <div class="flex w-full flex-wrap items-center justify-between gap-2 sm:w-auto sm:justify-end">
          <StatusBadge
            v-if="detail"
            :status="detail.status"
            class="order-first md:order-none"
          />
          <span
            v-else
            class="badge badge-sm order-first whitespace-nowrap md:order-none"
            :class="serviceStatusClass(meta.service.status, meta.service.active)"
          >
            {{ serviceStatusLabel(meta.service.status, meta.service.active) }}
          </span>
          <DetailMenu
            :name="meta.service.name"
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
        </div>
      </header>

      <p v-if="pendingFirstCheck" role="status" class="alert alert-info mb-4">
        First check is pending. Results will appear here after the next check.
      </p>

      <p v-if="pauseError || pinError" role="alert" class="alert alert-error mb-4">
        {{ pauseError || pinError }}
      </p>

      <div v-if="meta.service.paused" role="status" class="alert alert-warning mb-4">
        <span>
          <template v-if="isMonitor">
            Checks are paused for this monitor. The status below is the last known state and may be
            out of date.
          </template>
          <template v-else>
            Polling is paused for this service. The status below is the last known state and may
            be out of date.
          </template>
        </span>
      </div>

      <VendorStatus
        v-if="detail"
        :vendor="detail"
        :owner-id="meta.service.ownerId"
      />

      <p
        v-else
        class="mb-8 rounded-box border border-base-300 bg-base-100 p-6 text-center opacity-70 shadow-sm"
      >
        Nothing has been read from this vendor yet.
      </p>

      <FetchLog v-if="!detail" :slug="slug" :owner-id="meta.service.ownerId" :monitor="isMonitor" />

      <p
        v-if="!detail && !isMonitor && meta.service.url"
        class="mt-8 text-xs opacity-50"
      >
        Source:
        <a
          :href="meta.service.url"
          target="_blank"
          rel="noopener noreferrer"
          class="link break-all"
        >
          {{ meta.service.url }}
        </a>
      </p>

      <ServiceEditor
        v-if="editing"
        :slug="slug"
        @close="editing = false"
        @saved="onSaved"
      />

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

    <div v-else class="flex items-center justify-center gap-3 py-16 opacity-70">
      <span class="loading loading-spinner" />
      <span>Loading&hellip;</span>
    </div>
  </div>
</template>

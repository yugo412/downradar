<script setup lang="ts">
import type { AdminService, VendorDetail } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

const { user, canManageServices } = useAuth()
const now = useNow()

const route = useRoute()
const slug = computed(() => String(route.params.slug ?? ''))

const { data: meta, error: metaError, refresh: refreshMeta } = useFetch<{ service: AdminService }>(
  () => `/api/v1/services/${slug.value}`,
)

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
  const action = current.paused ? 'Resume' : 'Pause'
  if (current.kind === 'monitor') return `${action} checks`
  return `${action} ${current.status === 'no_match' ? 'detection' : 'polling'}`
})

const pauseTitle = computed(() => {
  const current = meta.value?.service
  if (!current) return ''
  if (current.kind === 'monitor') {
    return current.paused
      ? 'Start scheduled checks again and run one now.'
      : 'Stop scheduled checks and keep the last known state.'
  }
  if (current.paused) {
    return current.status === 'no_match'
      ? 'Let the hourly detection attempts continue.'
      : 'Start scheduled polls again and refresh its page.'
  }
  return current.status === 'no_match'
    ? 'Stop trying to match a profile for this page.'
    : 'Stop scheduled polls and keep the last known state on its page.'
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

async function onSaved(service: AdminService) {
  editing.value = false
  // A corrected address is where the row answers from now on.
  if (service.slug !== slug.value) {
    await navigateTo(`/services/${service.slug}`)
    return
  }
  await Promise.all([refreshMeta(), refreshDetail()])
}

// A pause is saved from inside the sheet, which stays open. The row and the
// vendor detail are read again so the badges and the note match it.
async function onChanged() {
  await Promise.all([refreshMeta(), refreshDetail()])
}

async function onRemoved() {
  editing.value = false
  await navigateTo(isMonitor.value ? '/monitors' : '/services')
}
</script>

<template>
  <div class="mx-auto max-w-6xl px-4 py-8">
    <NuxtLink :to="isMonitor ? '/monitors' : '/services'" class="link link-hover text-sm opacity-70">
      &larr; {{ isMonitor ? 'All monitors' : 'All services' }}
    </NuxtLink>

    <div v-if="metaError" role="alert" class="alert alert-error mt-6">
      <span>This service could not be loaded. It may belong to somebody else.</span>
    </div>

    <template v-else-if="meta">
      <header class="mt-4 mb-8 flex flex-wrap items-start justify-between gap-4">
        <div class="flex items-start gap-4 min-w-0">
          <VendorLogo :src="meta.service.logoUrl" :name="meta.service.name" :size="56" />
          <div class="min-w-0">
            <h1 class="text-3xl font-bold tracking-tight">{{ meta.service.name }}</h1>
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
                {{ monitorIntervalLabel(meta.service.pollIntervalSeconds) }} &middot;
                {{ monitorCheckCount(meta.service.components) }} &middot;
                {{ monitorIssueCadence() }}
                <template v-if="meta.service.paused"> &middot; checks paused</template>
                <template v-else-if="nextCheck"> &middot; next check {{ nextCheck }}</template>
              </span>
              <a
                v-if="!isMonitor && meta.service.url"
                :href="meta.service.url"
                target="_blank"
                rel="noopener noreferrer"
                class="link break-all"
              >
                {{ meta.service.url }}
              </a>
            </div>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button
            v-if="canPause"
            type="button"
            class="btn btn-ghost btn-sm gap-2"
            :disabled="pauseBusy"
            :title="pauseTitle"
            @click="togglePolling"
          >
            <span v-if="pauseBusy" class="loading loading-spinner loading-xs" />
            {{ pauseLabel }}
          </button>
          <button
            v-if="canEdit"
            type="button"
            class="btn btn-ghost btn-sm gap-2"
            @click="editing = true"
          >
            <svg
              xmlns="http://www.w3.org/2000/svg"
              class="h-3.5 w-3.5"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="m16.862 4.487 1.687-1.688a1.875 1.875 0 1 1 2.652 2.652L6.832 19.82a4.5 4.5 0 0 1-1.897 1.13l-2.685.8.8-2.685a4.5 4.5 0 0 1 1.13-1.897L16.863 4.487Zm0 0L19.5 7.125" />
            </svg>
            Quick edit
          </button>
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
        </div>
      </header>

      <p v-if="pendingFirstCheck" role="status" class="alert alert-info mb-4">
        First check is pending. Results will appear here after the next check.
      </p>

      <p v-if="pauseError" role="alert" class="alert alert-error mb-4">{{ pauseError }}</p>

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

      <ServiceEditor
        v-if="editing"
        :slug="slug"
        show-pin
        @close="editing = false"
        @saved="onSaved"
        @changed="onChanged"
        @removed="onRemoved"
      />
    </template>

    <div v-else class="flex items-center justify-center gap-3 py-16 opacity-70">
      <span class="loading loading-spinner" />
      <span>Loading&hellip;</span>
    </div>
  </div>
</template>

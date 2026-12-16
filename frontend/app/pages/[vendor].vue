<script setup lang="ts">
import type { AdminService, VendorDetail } from '~/types/api'

const { canManageServices } = useAuth()

const route = useRoute()
const slug = computed(() => String(route.params.vendor ?? ''))

const { data: vendor, error, refresh } = await useFetch<VendorDetail>(
  () => `/api/v1/vendors/${slug.value}`,
)

// A service that does not exist is a real 404, so links and search engines see
// the right answer. Anything else, such as the API restarting, stays on this
// page with a note: that is not the visitor's fault and it is usually brief.
if (error.value?.statusCode === 404) {
  throw createError({ statusCode: 404, statusMessage: 'Service not found', fatal: true })
}

const isMonitor = computed(() => vendor.value?.kind === 'monitor')
const editing = ref(false)

async function onSaved(service: AdminService) {
  editing.value = false
  // A corrected address is where the page answers from now on.
  if (service.slug !== vendor.value?.slug) {
    await navigateTo(`/${service.slug}`)
    return
  }
  await refresh()
}

// Pausing keeps the sheet open, so the page around it has to pick up the new
// state on its own: the note above the status is part of what changed.
async function onChanged() {
  await refresh()
}

// A removed service stops having a page to come back to, so the reader lands on
// the list where it can be restored from the Removed filter.
async function onRemoved() {
  editing.value = false
  await navigateTo(isMonitor.value ? '/monitors' : '/services')
}

useHead({ titleTemplate: null })

if (vendor.value) {
  const name = vendor.value.name
  const paused = Boolean(vendor.value.paused)
  const monitor = vendor.value.kind === 'monitor'
  const interval = vendor.value.pollIntervalSeconds
    ? monitorIntervalOptionLabel(vendor.value.pollIntervalSeconds)
    : ''
  if (monitor) {
    useSeoMeta({
      title: paused ? `${name} status: checks paused` : `${name} status: user-monitored checks`,
      description: paused
        ? `The last known ${name} status from a user-run HTTP monitor before checks were paused. It may be out of date.`
        : `Live status of ${name} from a user-run HTTP monitor${interval ? ` checked every ${interval}` : ''}. See component states and recent changes. Not an official status page.`,
      ogTitle: paused ? `${name} status: checks paused` : `${name} status: user-monitored checks`,
      ogDescription: paused
        ? `Last known status from a user-run HTTP monitor before checks were paused.`
        : `Live status from a user-run HTTP monitor${interval ? ` checked every ${interval}` : ''}. Not an official status page.`,
      ogType: 'website',
    })
    defineOgImage(
      'Card.takumi',
      {
        eyebrow: 'User monitor',
        name,
        description: paused
          ? 'Last known status and components from a user-run HTTP monitor. Checks are paused, so this may be out of date.'
          : `User-run HTTP checks${interval ? ` every ${interval}` : ''}. Status, components and recent changes.`,
        address: `downradar.info/${vendor.value.slug}`,
      },
      { alt: `${name} monitor on DownRadar` },
    )
  } else {
    useSeoMeta({
      title: paused ? `${name} status: polling paused` : `Is ${name} down right now?`,
      description: paused
        ? `The last known ${name} status, taken from the official status page before polling was paused. It may be out of date.`
        : `Live ${name} status and recent incidents, taken from the official status page. Check whether ${name} is down right now.`,
      ogTitle: paused ? `${name} status: polling paused` : `Is ${name} down right now?`,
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
      { alt: `${name} status on DownRadar` },
    )
  }
}

</script>

<template>
  <div class="mx-auto max-w-6xl px-4 py-8">
    <NuxtLink to="/" class="link link-hover text-sm opacity-70">&larr; All services</NuxtLink>

    <div v-if="error" role="alert" class="alert alert-error mt-6">
      <span>This service could not be loaded right now. The API may be restarting.</span>
    </div>

    <template v-else-if="vendor">
      <header class="mt-4 mb-8 flex flex-wrap items-start justify-between gap-4">
        <div class="flex items-start gap-4 min-w-0">
          <VendorLogo :src="vendor.logoUrl" :name="vendor.name" :size="56" />
          <div class="min-w-0">
            <h1 class="text-3xl font-bold tracking-tight">
              Is {{ vendor.name }} down right now?
            </h1>
            <p v-if="vendor.kind !== 'monitor' && vendor.url" class="mt-1 text-sm opacity-70">
              Source:
              <a :href="vendor.url" target="_blank" rel="noopener noreferrer" class="link">
                {{ vendor.url }}
              </a>
            </p>
            <div
              v-else-if="vendor.kind === 'monitor'"
              class="mt-2 flex flex-wrap items-center gap-2 text-sm opacity-80"
            >
              <span class="badge badge-info badge-sm">User monitor</span>
              <span>Monitored by {{ vendor.ownerName || 'a DownRadar user' }}</span>
              <span v-if="vendor.pollIntervalSeconds">
                &middot; HTTP ping every {{ monitorIntervalOptionLabel(vendor.pollIntervalSeconds) }},
                {{ monitorIssueCadence() }}
              </span>
              <span class="text-xs opacity-70">Not an official status page.</span>
            </div>
          </div>
        </div>
        <div class="flex items-center gap-2">
          <ClientOnly>
            <button
              v-if="canManageServices"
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
          </ClientOnly>
          <AlertBell
            :slug="vendor.slug"
            :name="vendor.name"
            :status="vendor.status"
            :components="vendor.componentsList ?? []"
          />
          <!-- The status is what the page is about, so on a narrow screen where
               this row drops below the title it reads first, before the actions.
               From md up the whole row sits to the right and the badge goes back
               to the end of it. -->
          <StatusBadge :status="vendor.status" class="order-first md:order-none" />
        </div>
      </header>

      <div v-if="vendor.pinned" class="mb-6 flex flex-wrap items-center gap-2 text-sm">
        <span class="badge badge-primary badge-sm">Pinned</span>
        <span class="opacity-70">
          Staff put this service at the top of the board while it is drawing attention.
        </span>
      </div>

      <div v-if="vendor.paused" role="status" class="alert alert-warning mb-8">
        <span>
          <template v-if="vendor.kind === 'monitor'">
            Checks are paused for this monitor. The status below is the last known state and may
            be out of date.
          </template>
          <template v-else>
            Polling is paused for this service. The status below is the last known state and may
            be out of date.
          </template>
        </span>
      </div>

      <VendorStatus :vendor="vendor" />

      <ClientOnly>
        <ServiceEditor
          v-if="editing && canManageServices"
          :slug="vendor.slug"
          show-remove
          show-pin
          @close="editing = false"
          @saved="onSaved"
          @changed="onChanged"
          @removed="onRemoved"
        />
      </ClientOnly>
    </template>

    <div v-else class="flex items-center gap-3 py-16 justify-center opacity-70">
      <span class="loading loading-spinner" />
      <span>Loading…</span>
    </div>
  </div>
</template>

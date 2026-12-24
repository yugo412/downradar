<script setup lang="ts">
import type { AdminService, VendorDetail } from '~/types/api'

const { user, loaded, canManageServices, isAdmin } = useAuth()

const route = useRoute()
const slug = computed(() => String(route.params.vendor ?? ''))

const { data: vendor, error, refresh } = await useFetch<VendorDetail>(
  () => `/api/v1/vendors/${slug.value}`,
)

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

// The public payload does not carry an owner id, so a signed-in owner asks for
// their own management row. It says whether the check URLs are theirs to see and
// which actions the page may offer them.
const ownerId = ref<number | undefined>(undefined)
const ownsVendor = ref(false)
watch(
  [loaded, user],
  async () => {
    ownerId.value = undefined
    ownsVendor.value = false
    if (!loaded.value || !user.value || !vendor.value) return
    try {
      const res = await $fetch<{ service: AdminService }>(
        `/api/v1/services/${slug.value}`,
      )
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
  return current.kind === 'monitor'
    ? `${current.name} is taken off the site and stops being checked. Its history is kept.`
    : `${current.name} is taken off the site and stops being polled. Its history is kept.`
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
  const name = vendor.value.name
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
    <div class="breadcrumbs text-sm" aria-label="Breadcrumb">
      <ul>
        <li><NuxtLink to="/all-services">All services</NuxtLink></li>
        <li v-if="vendor.group">
          <NuxtLink :to="`/groups/${vendor.group.slug}`">{{ vendor.group.name }}</NuxtLink>
        </li>
        <li>{{ vendor.name }}</li>
      </ul>
    </div>

    <div v-if="error" role="alert" class="alert alert-error mt-6">
      <span>This service could not be loaded right now. The API may be restarting.</span>
    </div>

    <template v-else-if="vendor">
      <header class="mt-4 mb-8 flex flex-wrap items-start justify-between gap-4">
        <div class="min-w-0">
          <div class="flex items-center gap-3">
            <VendorLogo :src="vendor.logoUrl" :name="vendor.name" :size="36" />
            <h1 class="text-2xl font-bold tracking-tight sm:text-3xl">
              Is {{ vendor.name }} down right now?
            </h1>
          </div>
        </div>
        <div class="flex w-full items-center justify-between gap-2 sm:w-auto sm:justify-end">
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
          <ClientOnly>
            <DetailMenu
              :name="vendor.name"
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
      </header>

      <p v-if="pauseError || pinError" role="alert" class="alert alert-error mb-4">
        {{ pauseError || pinError }}
      </p>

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

    <div v-else class="flex items-center gap-3 py-16 justify-center opacity-70">
      <span class="loading loading-spinner" />
      <span>Loading…</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import type {
  AdminProfile,
  AdminService,
  MonitorFormPayload,
  ServicePayload,
  ServiceStatus,
} from '~/types/api'

const props = withDefaults(
  defineProps<{
    slug: string
    presetStatus?: ServiceStatus
    heading?: string
    // Removal is offered only by the vendor page's quick edit, where the row has
    // no actions of its own. Pinning is passed wherever the sheet is opened.
    showRemove?: boolean
    showPin?: boolean
  }>(),
  { presetStatus: undefined, heading: '', showRemove: false, showPin: false },
)

const emit = defineEmits<{
  close: []
  saved: [service: AdminService]
  changed: [service: AdminService]
  removed: []
}>()

const { user, canManageServices, isAdmin } = useAuth()

const profiles = ref<AdminProfile[]>([])
const categories = ref<string[]>([])
const service = ref<AdminService | null>(null)
const loading = ref(true)
const busy = ref(false)
const error = ref('')

const isMonitor = computed(() => service.value?.kind === 'monitor')
const ownsService = computed(
  () => Boolean(service.value?.ownerId && service.value.ownerId === user.value?.id),
)

// Pausing is the same change the service page makes, kept beside the form so a
// pause does not have to be saved with the fields. A monitor belongs to its
// owner, who may pause or resume it; a status page's polling stays staff's.
const pausing = ref(false)
const pauseError = ref('')
const canPause = computed(() => {
  const current = service.value
  if (!current || !current.active) return false
  if (current.kind === 'monitor') {
    return (canManageServices.value || ownsService.value) && current.status === 'published'
  }
  return (
    canManageServices.value &&
    (current.status === 'published' || current.status === 'no_match')
  )
})

const pauseTitle = computed(() => {
  const current = service.value
  if (!current) return ''
  if (current.kind === 'monitor') return 'Scheduled checks'
  return current.status === 'no_match' ? 'Profile detection' : 'Scheduled polling'
})

const pauseDescription = computed(() => {
  const current = service.value
  if (!current) return ''
  if (current.kind === 'monitor') {
    return current.paused
      ? 'Paused. Checks do not run and the last known state is kept.'
      : `Running on its schedule, ${monitorIntervalLabel(current.pollIntervalSeconds)}.`
  }
  return current.status === 'no_match'
    ? (current.paused
      ? 'Paused. The page is not checked for a profile.'
      : 'Trying to match a profile on its usual schedule.')
    : (current.paused
      ? 'Paused. The last known state stays on the page.'
      : 'Running on its usual schedule.')
})

const pauseButtonLabel = computed(() => {
  const current = service.value
  if (!current) return ''
  const action = current.paused ? 'Resume' : 'Pause'
  if (current.kind === 'monitor') return `${action} checks`
  return `${action} ${current.status === 'no_match' ? 'detection' : 'polling'}`
})

const pauseButtonTitle = computed(() => {
  const current = service.value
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

// Pinning is the admin's, and the button only appears where the sheet was asked
// to carry it. Any live, published row can be pinned; a pin taken out during a
// problem clears itself when the service recovers.
const pinning = ref(false)
const pinError = ref('')
const canPin = computed(
  () =>
    props.showPin &&
    isAdmin.value &&
    Boolean(service.value?.active) &&
    service.value?.status === 'published' &&
    (service.value?.kind !== 'monitor' || service.value?.visibility === 'public'),
)

async function togglePin() {
  const current = service.value
  if (!current) return

  pinning.value = true
  pinError.value = ''
  try {
    const res = await $fetch<{ pinned: boolean }>(`/api/v1/services/${props.slug}/pin`, {
      method: 'POST',
      body: { pinned: !current.pinned },
    })
    const next = { ...current, pinned: res.pinned }
    service.value = next
    emit('changed', next)
  } catch (err) {
    pinError.value = apiError(err, 'Could not change the pin.')
  } finally {
    pinning.value = false
  }
}

// Removing is the admin's alone for a status page, and the owner's or staff's for
// a monitor. The confirmation says what happens to the row first.
const confirmingRemove = ref(false)
const removeBusy = ref(false)
const removeError = ref('')
const canRemove = computed(() => {
  const current = service.value
  if (!current) return false
  if (current.kind === 'monitor') {
    return current.active && (canManageServices.value || ownsService.value)
  }
  return props.showRemove && isAdmin.value
})

const removeMessage = computed(() => {
  const current = service.value
  if (!current) return ''
  if (current.kind === 'monitor') {
    return `${current.name} is taken off the site and stops being checked. Its history is kept.`
  }
  if (current.status === 'proposed') {
    return `${current.name} was only a suggestion, so it is deleted for good. Nothing else is affected.`
  }
  return `${current.name} is taken off the site and stops being polled. Its history is kept, and it can be restored from the Removed filter.`
})

function cancelRemove() {
  confirmingRemove.value = false
  removeError.value = ''
}

async function removeService() {
  if (!service.value) return

  removeBusy.value = true
  removeError.value = ''
  try {
    await $fetch(`/api/v1/services/${props.slug}`, { method: 'DELETE' })
    confirmingRemove.value = false
    emit('removed')
  } catch (err) {
    removeError.value = apiError(err, 'Could not remove the service.')
  } finally {
    removeBusy.value = false
  }
}

async function togglePause() {
  if (!service.value) return

  pausing.value = true
  pauseError.value = ''
  try {
    const res = await $fetch<{ service: AdminService }>(
      `/api/v1/services/${props.slug}`,
      { method: 'PATCH', body: { paused: !service.value.paused } },
    )
    service.value = res.service
    emit('changed', res.service)
  } catch (err) {
    pauseError.value = apiError(err, 'Could not change polling.')
  } finally {
    pausing.value = false
  }
}

onMounted(async () => {
  try {
    const serviceResult = await $fetch<{ service: AdminService }>(
      `/api/v1/services/${props.slug}`,
    )
    service.value = props.presetStatus
      ? { ...serviceResult.service, status: props.presetStatus }
      : serviceResult.service
    if (serviceResult.service.kind !== 'monitor') {
      const [profileResult, categoryResult] = await Promise.all([
        $fetch<{ profiles: AdminProfile[] }>('/api/v1/profiles'),
        $fetch<{ categories: string[] }>('/api/v1/categories'),
      ])
      profiles.value = profileResult.profiles
      categories.value = categoryResult.categories
    }
  } catch (err) {
    error.value = apiError(err, 'Could not load the service.')
  } finally {
    loading.value = false
  }
})

async function save(payload: ServicePayload) {
  busy.value = true
  error.value = ''

  try {
    const res = await $fetch<{ service: AdminService }>(
      `/api/v1/services/${props.slug}`,
      { method: 'PATCH', body: payload },
    )
    emit('saved', res.service)
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}

// A monitor saves its fields first, then adds, edits and finally removes its
// components. Adding before removing lets a person replace the last component
// without tripping the at-least-one rule.
async function saveMonitor(payload: MonitorFormPayload) {
  const current = service.value
  if (!current) return
  busy.value = true
  error.value = ''

  try {
    await $fetch(`/api/v1/monitors/${props.slug}`, {
      method: 'PATCH',
      body: {
        name: payload.name,
        visibility: payload.visibility,
        pollIntervalSeconds: payload.pollIntervalSeconds,
      },
    })

    const initialBySource = new Map(
      (current.monitorComponents ?? []).map((component) => [component.sourceId, component]),
    )

    for (const component of payload.components) {
      if (component.sourceId) continue
      await $fetch(`/api/v1/monitors/${props.slug}/components`, {
        method: 'POST',
        body: { name: component.name, url: component.url },
      })
    }

    for (const component of payload.components) {
      if (!component.sourceId) continue
      const existing = initialBySource.get(component.sourceId)
      if (!existing) continue
      if (existing.name === component.name && existing.url === component.url) continue
      await $fetch(`/api/v1/monitors/${props.slug}/components/${component.sourceId}`, {
        method: 'PATCH',
        body: {
          name: component.name,
          url: component.url,
          ...(component.timeoutMs != null ? { timeoutMs: component.timeoutMs } : {}),
        },
      })
    }

    for (const sourceId of payload.removedSourceIds) {
      await $fetch(`/api/v1/monitors/${props.slug}/components/${sourceId}`, {
        method: 'DELETE',
      })
    }

    const fresh = await $fetch<{ service: AdminService }>(`/api/v1/services/${props.slug}`)
    service.value = fresh.service
    emit('saved', fresh.service)
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div
    class="fixed inset-0 z-50 overflow-y-auto bg-black/50 p-4"
    role="dialog"
    aria-modal="true"
    @click.self="emit('close')"
  >
    <div class="mx-auto my-8 w-full max-w-2xl rounded-box border border-base-300 bg-base-100 shadow-xl">
      <div class="flex items-center justify-between border-b border-base-300 px-5 py-3">
        <h2 class="text-lg font-semibold">
          {{ heading || (service ? `Edit ${service.name}` : 'Edit service') }}
        </h2>
        <button type="button" class="btn btn-ghost btn-sm" aria-label="Close" @click="emit('close')">
          ✕
        </button>
      </div>

      <div class="p-5">
        <div v-if="loading" class="flex justify-center py-10">
          <span class="loading loading-spinner" />
        </div>
        <template v-else>
          <div
            v-if="canPause && service"
            class="mb-5 flex flex-wrap items-start justify-between gap-3 rounded-box border border-base-300 p-4"
          >
            <div>
              <p class="text-sm font-medium">{{ pauseTitle }}</p>
              <p class="text-sm opacity-70">{{ pauseDescription }}</p>
            </div>
            <button
              type="button"
              class="btn btn-sm gap-2"
              :disabled="pausing || busy"
              :title="pauseButtonTitle"
              @click="togglePause"
            >
              <span v-if="pausing" class="loading loading-spinner loading-xs" />
              {{ pauseButtonLabel }}
            </button>
            <p v-if="pauseError" role="alert" class="w-full text-sm text-error">
              {{ pauseError }}
            </p>
          </div>

          <div
            v-if="canPin && service"
            class="mb-5 flex flex-wrap items-start justify-between gap-3 rounded-box border border-base-300 p-4"
          >
            <div>
              <p class="text-sm font-medium">Board highlight</p>
              <p class="text-sm opacity-70">
                {{
                  service.pinned
                    ? 'This service sits above the rest of the board. A pin taken out during a problem clears itself once the service recovers.'
                    : 'Pin this service above the rest of the board, so it is the first thing a reader sees.'
                }}
              </p>
            </div>
            <button
              type="button"
              class="btn btn-sm gap-2"
              :disabled="pinning || busy"
              @click="togglePin"
            >
              <span v-if="pinning" class="loading loading-spinner loading-xs" />
              {{ service.pinned ? 'Unpin' : 'Pin to top' }}
            </button>
            <p v-if="pinError" role="alert" class="w-full text-sm text-error">
              {{ pinError }}
            </p>
          </div>

          <MonitorForm
            v-if="isMonitor"
            :key="service?.slug ?? 'missing'"
            :initial="service"
            submit-label="Save changes"
            :busy="busy || pausing"
            :error="error"
            @submit="saveMonitor"
            @cancel="emit('close')"
          />
          <ServiceForm
            v-else
            :key="service?.slug ?? 'missing'"
            :initial="service"
            :profiles="profiles"
            :categories="categories"
            show-visibility
            :can-choose-profile="canManageServices"
            :show-slug="canManageServices"
            submit-label="Save changes"
            :busy="busy || pausing"
            :error="error"
            :show-status="canManageServices"
            @submit="save"
            @cancel="emit('close')"
          />

          <div
            v-if="canRemove && service"
            class="mt-6 border-t border-base-300 pt-5"
          >
            <h3 class="text-sm font-semibold text-error">
              {{ isMonitor ? 'Delete monitor' : 'Remove service' }}
            </h3>
            <p class="mt-1 text-sm opacity-70">{{ removeMessage }}</p>
            <button
              type="button"
              class="btn btn-error btn-sm mt-3"
              :disabled="busy || pausing || removeBusy"
              @click="confirmingRemove = true"
            >
              {{ isMonitor ? 'Delete monitor' : 'Remove service' }}
            </button>
          </div>
        </template>
      </div>
    </div>

    <ConfirmDialog
      v-if="confirmingRemove"
      :heading="isMonitor ? 'Delete this monitor?' : 'Remove this service?'"
      :message="removeMessage"
      :confirm-label="isMonitor ? 'Delete monitor' : 'Remove service'"
      :busy="removeBusy"
      :error="removeError"
      @cancel="cancelRemove"
      @confirm="removeService"
    />
  </div>
</template>

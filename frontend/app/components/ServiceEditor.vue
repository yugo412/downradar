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
  }>(),
  { presetStatus: undefined, heading: '' },
)

const emit = defineEmits<{
  close: []
  saved: [service: AdminService]
}>()

const { canManageServices } = useAuth()

const profiles = ref<AdminProfile[]>([])
const categories = ref<string[]>([])
const service = ref<AdminService | null>(null)
const loading = ref(true)
const busy = ref(false)
const error = ref('')

const isMonitor = computed(() => service.value?.kind === 'monitor')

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
          <MonitorForm
            v-if="isMonitor"
            :key="service?.slug ?? 'missing'"
            :initial="service"
            submit-label="Save changes"
            :busy="busy"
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
            :show-group="canManageServices"
            :can-create-group="canManageServices"
            submit-label="Save changes"
            :busy="busy"
            :error="error"
            :show-status="canManageServices"
            @submit="save"
            @cancel="emit('close')"
          />

        </template>
      </div>
    </div>

  </div>
</template>

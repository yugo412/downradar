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

    const componentBody = (component: MonitorComponentDraft) => ({
      name: component.name,
      url: component.url,
      timeoutMs: component.timeoutMs,
      method: component.method,
      intervalSeconds: component.intervalSeconds ?? null,
      authType: component.authType,
      authUsername: component.authUsername,
      authPassword: component.authPassword,
      authToken: component.authToken,
      headers: component.headers ?? {},
      body: component.body,
      bodyType: component.bodyType,
    })

    for (const component of payload.components) {
      if (component.sourceId) continue
      await $fetch(`/api/v1/monitors/${props.slug}/components`, {
        method: 'POST',
        body: componentBody(component),
      })
    }

    for (const component of payload.components) {
      if (!component.sourceId) continue
      const existing = initialBySource.get(component.sourceId)
      if (!existing) continue
      await $fetch(`/api/v1/monitors/${props.slug}/components/${component.sourceId}`, {
        method: 'PATCH',
        body: componentBody(component),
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
  <AppModal :open="true" labelled-by="service-editor-title" size="lg" @close="emit('close')">
    <div class="modal-header pb-2">
      <div class="min-w-0">
        <h2 id="service-editor-title" class="truncate text-base font-bold tracking-tight">
          {{ heading || (service ? `Edit ${serviceDisplayName(service)}` : 'Edit service') }}
        </h2>
        <p class="mt-0.5 text-xs text-base-content/45">
          <template v-if="isMonitor">The monitor and the URLs it checks.</template>
          <template v-else>Changes are saved to this row and read on the next poll.</template>
        </p>
      </div>
      <button
        type="button"
        class="btn btn-text btn-xs btn-circle h-7 w-7 shrink-0 text-base-content/40"
        aria-label="Close dialog"
        @click="emit('close')"
      >
        <AppIcon name="x" class="size-4" />
      </button>
    </div>

    <div class="modal-body overflow-y-auto py-3">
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
  </AppModal>
</template>

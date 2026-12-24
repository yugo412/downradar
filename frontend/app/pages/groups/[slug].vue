<script setup lang="ts">
import type { AdminService, GroupDetail, GroupPayload } from '~/types/api'

const route = useRoute()
const slug = computed(() => String(route.params.slug ?? ''))

const { data, error, refresh } = await useFetch<{ group: GroupDetail }>(
  () => `/api/v1/groups/${slug.value}`,
)

if (error.value?.statusCode === 404) {
  throw createError({ statusCode: 404, statusMessage: 'Group not found', fatal: true })
}

const { canManageServices } = useAuth()

const group = computed(() => data.value?.group)

// The header shows the address the way a person says it: the protocol is what
// the link carries, not what the label has to repeat.
function displayURL(value: string): string {
  return value.replace(/^https?:\/\//i, '').replace(/\/+$/, '')
}

useSeoMeta({
  title: () => `${group.value?.name ?? 'Group'} status`,
  description: () =>
    `The services in ${group.value?.name ?? 'this group'} and their current status.`,
})

const search = ref('')
const statusFilter = ref<string[]>([])

const searched = computed(() => {
  const rows = group.value?.services ?? []
  const query = search.value.trim().toLowerCase()
  if (!query) return rows
  return rows.filter(
    (service) =>
      service.name.toLowerCase().includes(query) ||
      (service.category ?? '').toLowerCase().includes(query) ||
      (service.aliases ?? []).some((alias) => alias.toLowerCase().includes(query)),
  )
})

// The chips count what the search left, so the number beside a state always
// agrees with the cards under it, the way the home page does it.
const statusOptions = computed(() =>
  statusCounts(searched.value, (service) => service.status, statusFilter.value),
)

const matched = computed(() => {
  if (!statusFilter.value.length) return searched.value
  return searched.value.filter((service) => statusFilter.value.includes(service.status))
})

const editing = ref(false)
const busy = ref(false)
const formError = ref('')

const addBusy = ref(false)
const addError = ref('')

const removing = ref(false)
const removeBusy = ref(false)
const removeError = ref('')

async function save(payload: GroupPayload) {
  busy.value = true
  formError.value = ''

  try {
    await $fetch(`/api/v1/staff/groups/${slug.value}`, {
      method: 'PATCH',
      body: payload,
    })
    editing.value = false
    await refresh()
  } catch (err) {
    formError.value = apiError(err)
  } finally {
    busy.value = false
  }
}

// The edit panel is also where a group is filled: the picker searches the
// catalogue, and the service moves into this group through its own edit route.
async function addService(service: AdminService) {
  const current = group.value
  if (!current) return

  addBusy.value = true
  addError.value = ''

  try {
    await $fetch(`/api/v1/services/${service.slug}`, {
      method: 'PATCH',
      body: { groupId: current.id },
    })
    await refresh()
  } catch (err) {
    addError.value = apiError(err, 'Could not add the service.')
  } finally {
    addBusy.value = false
  }
}

async function remove() {
  removeBusy.value = true
  removeError.value = ''

  try {
    await $fetch(`/api/v1/staff/groups/${slug.value}`, { method: 'DELETE' })
    await navigateTo('/groups')
  } catch (err) {
    removeError.value = apiError(err, 'Could not delete the group.')
  } finally {
    removeBusy.value = false
  }
}
</script>

<template>
  <div class="mx-auto max-w-6xl px-4 py-8">
    <div class="breadcrumbs text-sm" aria-label="Breadcrumb">
      <ul>
        <li><NuxtLink to="/all-services">All services</NuxtLink></li>
        <li v-if="group">{{ group.name }}</li>
      </ul>
    </div>

    <div v-if="error" role="alert" class="alert alert-error mt-6">
      <span>This group could not be loaded right now. The API may be restarting.</span>
    </div>

    <template v-else-if="group">
      <header class="mt-4 mb-8 flex flex-wrap items-start justify-between gap-4">
        <div class="flex min-w-0 items-center gap-3">
          <VendorLogo :src="group.logoUrl" :name="group.name" :size="36" />
          <div class="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1">
            <h1 class="text-2xl font-bold tracking-tight sm:text-3xl">{{ group.name }}</h1>
            <a
              v-if="group.url"
              :href="group.url"
              target="_blank"
              rel="noreferrer"
              class="link link-hover text-sm opacity-70 break-all"
            >
              {{ displayURL(group.url) }}
            </a>
          </div>
        </div>

        <div v-if="canManageServices">
          <GroupMenu
            :name="group.name"
            @edit="editing = true"
            @remove="removing = true"
          />
        </div>
      </header>

      <div v-if="editing" class="mb-8 rounded-box border border-base-300 bg-base-100 p-5 shadow-sm">
        <GroupForm
          :initial="group"
          submit-label="Save changes"
          :busy="busy"
          :error="formError"
          @submit="save"
          @cancel="editing = false"
        />

        <div class="mt-6 border-t border-base-300 pt-5">
          <ServicePicker :group-id="group.id" @select="addService" />
          <p v-if="addBusy" class="mt-2 text-sm opacity-70">Adding the service…</p>
          <p v-else-if="addError" role="alert" class="mt-2 text-sm text-error">{{ addError }}</p>
          <p v-else class="mt-2 text-xs opacity-60">
            Pick a service from the list to put it in this group. A service already in another
            group moves here.
          </p>
        </div>
      </div>

      <div class="mb-4 flex flex-col gap-3">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <input
            v-model="search"
            type="search"
            class="input input-bordered w-full sm:max-w-sm"
            placeholder="Search a service or a category"
          />
          <p class="text-sm opacity-60">
            {{ matched.length }} of {{ group.services.length }} services
          </p>
        </div>

        <StatusFilter
          v-model="statusFilter"
          :statuses="statusOptions"
          label="Filter services by status"
        />
      </div>

      <div
        v-if="!group.services.length"
        class="rounded-box border border-base-300 bg-base-100 p-10 text-center"
      >
        <p class="font-medium">No services in this group yet.</p>
        <p v-if="canManageServices" class="mt-1 text-sm opacity-70">
          Open a service, edit it, and pick this group in the group field.
        </p>
      </div>

      <div
        v-else-if="!matched.length"
        class="rounded-box border border-base-300 bg-base-100 p-10 text-center"
      >
        <p v-if="search.trim()" class="font-medium">
          No service matches “{{ search.trim() }}”.
        </p>
        <p v-else class="font-medium">No service is in the picked states.</p>
      </div>

      <ul v-else class="divide-y divide-base-300 rounded-box border border-base-300 bg-base-100">
        <li v-for="service in matched" :key="service.slug">
          <NuxtLink
            :to="`/${service.slug}`"
            class="flex items-center gap-3 px-4 py-3 hover:bg-base-200"
          >
            <VendorLogo :src="service.logoUrl" :name="service.name" :size="28" />
            <span class="min-w-0 flex-1">
              <span class="block font-medium">{{ service.name }}</span>
              <span v-if="service.category" class="block text-xs opacity-60">
                {{ service.category }}
              </span>
            </span>
            <StatusBadge :status="service.status" size="sm" />
          </NuxtLink>
        </li>
      </ul>
    </template>

    <ConfirmDialog
      v-if="removing && group"
      heading="Delete group"
      :message="`${group.name} is deleted for good. Its services stay on the site and simply leave the group.`"
      confirm-label="Delete"
      :busy="removeBusy"
      :error="removeError"
      @cancel="removing = false"
      @confirm="remove"
    />
  </div>
</template>

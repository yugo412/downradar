<script setup lang="ts">
import type { GroupSummary } from '~/types/api'

definePageMeta({ middleware: 'staff', ssr: false })

useSeoMeta({ title: 'Groups', robots: 'noindex, nofollow' })

const groups = ref<GroupSummary[]>([])
const loading = ref(true)
const error = ref('')

onMounted(async () => {
  try {
    const res = await $fetch<{ groups: GroupSummary[] }>('/api/v1/staff/groups')
    groups.value = res.groups
  } catch (err) {
    error.value = apiError(err, 'Could not load the groups.')
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <div class="mx-auto max-w-6xl px-4 py-8">
    <header class="mb-6 flex flex-wrap items-end justify-between gap-3">
      <div>
        <h1 class="text-2xl font-bold tracking-tight">Groups</h1>
        <p class="mt-1 text-sm opacity-70">
          Groups collect the services that belong to one product, so Jira, Confluence and the rest
          sit together under Atlassian.
        </p>
      </div>
      <NuxtLink to="/groups/new" class="btn btn-primary btn-sm">New group</NuxtLink>
    </header>

    <div v-if="error" role="alert" class="alert alert-error">
      <span>{{ error }}</span>
    </div>

    <div v-else-if="loading" class="flex justify-center py-12">
      <span class="loading loading-spinner" />
    </div>

    <div
      v-else-if="!groups.length"
      class="rounded-box border border-base-300 bg-base-100 p-10 text-center"
    >
      <p class="font-medium">No groups yet.</p>
      <p class="mt-1 text-sm opacity-70">
        Create one, then pick it while editing a service to put that service in it.
      </p>
      <NuxtLink to="/groups/new" class="btn btn-primary btn-sm mt-4">New group</NuxtLink>
    </div>

    <div v-else class="overflow-x-auto rounded-box border border-base-300 bg-base-100">
      <table class="table">
        <thead>
          <tr>
            <th>Group</th>
            <th>URL</th>
            <th class="text-right">Services</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="group in groups" :key="group.id" class="hover:bg-base-200">
            <td>
              <NuxtLink :to="`/groups/${group.slug}`" class="flex items-center gap-3">
                <VendorLogo :src="group.logoUrl" :name="group.name" :size="28" />
                <span class="font-medium">{{ group.name }}</span>
              </NuxtLink>
            </td>
            <td class="max-w-xs">
              <a
                v-if="group.url"
                :href="group.url"
                target="_blank"
                rel="noreferrer"
                class="link link-hover text-sm break-all"
              >
                {{ group.url }}
              </a>
              <span v-else class="opacity-50">—</span>
            </td>
            <td class="text-right tabular-nums">{{ group.serviceCount }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

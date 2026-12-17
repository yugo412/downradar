<script setup lang="ts">
import type { GroupPayload } from '~/types/api'

definePageMeta({ middleware: 'staff', ssr: false })

useSeoMeta({ title: 'New group', robots: 'noindex, nofollow' })

const busy = ref(false)
const error = ref('')

async function save(payload: GroupPayload) {
  busy.value = true
  error.value = ''

  try {
    const res = await $fetch<{ slug: string }>('/api/v1/staff/groups', {
      method: 'POST',
      body: payload,
    })
    await navigateTo(`/groups/${res.slug}`)
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="mx-auto max-w-2xl px-4 py-8">
    <div class="breadcrumbs text-sm" aria-label="Breadcrumb">
      <ul>
        <li><NuxtLink to="/groups">Groups</NuxtLink></li>
        <li>New group</li>
      </ul>
    </div>

    <h1 class="mt-4 text-2xl font-bold tracking-tight">New group</h1>
    <p class="mt-1 text-sm opacity-70">
      The address is made from the name. Services are put in the group from their edit form.
    </p>

    <div class="mt-6 rounded-box border border-base-300 bg-base-100 p-5 shadow-sm">
      <GroupForm submit-label="Create group" :busy="busy" :error="error" @submit="save" @cancel="navigateTo('/groups')" />
    </div>
  </div>
</template>

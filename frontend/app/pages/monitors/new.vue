<script setup lang="ts">
import type { AdminService, MonitorConfig, MonitorFormPayload } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Monitor a website', robots: 'noindex, nofollow' })

const { data: monitorConfig, pending: configPending } = await useFetch<MonitorConfig>(
  '/api/v1/monitors/config',
)
const busy = ref(false)
const error = ref('')

async function save(payload: MonitorFormPayload) {
  busy.value = true
  error.value = ''

  try {
    const res = await $fetch<{ service: AdminService }>('/api/v1/monitors', {
      method: 'POST',
      body: {
        name: payload.name,
        visibility: payload.visibility,
        pollIntervalSeconds: payload.pollIntervalSeconds,
        components: payload.components.map((component) => ({
          name: component.name,
          url: component.url,
        })),
      },
    })
    await navigateTo(`/services/${res.service.slug}?created=monitor`)
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="mx-auto max-w-2xl px-4 py-8">
    <NuxtLink to="/monitors" class="link link-hover text-sm opacity-70">
      &larr; All monitors
    </NuxtLink>

    <h1 class="mt-4 text-2xl font-bold tracking-tight">Monitor a website</h1>
    <p class="mt-1 text-sm opacity-70">
      Checks URLs you choose yourself on a schedule and records their status and history.
    </p>

    <div class="mt-6 rounded-box border border-base-300 bg-base-100 p-5 shadow-sm">
      <div v-if="configPending" class="flex justify-center py-10">
        <span class="loading loading-spinner" />
      </div>
      <MonitorForm
        v-else
        :default-interval="monitorConfig?.defaultIntervalSeconds ?? 900"
        submit-label="Create monitor"
        :busy="busy"
        :error="error"
        @submit="save"
        @cancel="navigateTo('/monitors')"
      />
    </div>
  </div>
</template>

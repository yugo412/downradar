<script setup lang="ts">
withDefaults(defineProps<{ signedIn?: boolean }>(), { signedIn: false })
</script>

<template>
  <section class="rounded-box border border-base-300 bg-base-100 p-6 shadow-sm md:p-8">
    <h2 class="text-xl font-semibold">
      {{ signedIn ? 'Your monitors will appear here' : 'Monitor a website yourself' }}
    </h2>
    <p class="mt-2 text-sm opacity-80">
      Not every site publishes a status page. A monitor checks the URLs you choose, on the schedule
      you set, and keeps a history of what it finds.
    </p>

    <div class="mt-6 grid gap-4 md:grid-cols-3">
      <div>
        <h3 class="text-sm font-semibold">What it checks</h3>
        <p class="mt-1 text-sm opacity-70">
          A homepage, an API health endpoint, or a status page nothing else covers yet.
        </p>
      </div>
      <div>
        <h3 class="text-sm font-semibold">What it records</h3>
        <p class="mt-1 text-sm opacity-70">
          Whether the URL answered, how long it took, and every change since the monitor was added.
        </p>
      </div>
      <div>
        <h3 class="text-sm font-semibold">When it helps</h3>
        <p class="mt-1 text-sm opacity-70">
          Your own product, a vendor without an official status page, or an endpoint only you care
          about.
        </p>
      </div>
    </div>

    <NuxtLink
      v-if="signedIn"
      to="/monitors/new"
      class="btn btn-primary btn-lg mt-6 w-full"
    >
      Monitor a website
    </NuxtLink>
    <NuxtLink
      v-else
      :to="{ path: '/login', query: { next: '/monitors' } }"
      class="btn btn-primary btn-lg mt-6 w-full"
    >
      Sign in to monitor a website
    </NuxtLink>

    <p class="mt-4 text-xs opacity-60">
      Public monitors still appear in the catalogue for everyone. This page only lists the monitors
      you own.
    </p>
  </section>
</template>

<script setup lang="ts">
withDefaults(defineProps<{ signedIn?: boolean }>(), { signedIn: false })
</script>

<template>
  <section
    class="rounded-2xl border border-base-300 bg-base-100 p-6 shadow-sm sm:p-8"
    aria-labelledby="monitor-intro-title"
  >
    <div class="flex items-center gap-2.5">
      <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
        <AppIcon name="radio" class="size-5" />
      </span>
      <div>
        <h2 id="monitor-intro-title" class="text-lg font-bold tracking-tight">
          {{ signedIn ? 'Your monitors will appear here' : 'Monitor a website yourself' }}
        </h2>
        <p class="mt-0.5 text-sm leading-relaxed text-base-content/50">
          Not every site publishes a status page. A monitor checks the URLs you choose, on the
          schedule you set, and keeps a history of what it finds.
        </p>
      </div>
    </div>

    <div class="mt-6 grid gap-4 sm:grid-cols-3">
      <div class="rounded-xl border border-base-300/70 bg-base-200/35 p-4">
        <h3 class="text-sm font-semibold">What it checks</h3>
        <p class="mt-1 text-xs leading-relaxed text-base-content/50">
          A homepage, an API health endpoint, or a status page nothing else covers yet.
        </p>
      </div>
      <div class="rounded-xl border border-base-300/70 bg-base-200/35 p-4">
        <h3 class="text-sm font-semibold">What it records</h3>
        <p class="mt-1 text-xs leading-relaxed text-base-content/50">
          Whether the URL answered, how long it took, and every change since the monitor was added.
        </p>
      </div>
      <div class="rounded-xl border border-base-300/70 bg-base-200/35 p-4">
        <h3 class="text-sm font-semibold">When it helps</h3>
        <p class="mt-1 text-xs leading-relaxed text-base-content/50">
          Your own product, a vendor without an official status page, or an endpoint only you care
          about.
        </p>
      </div>
    </div>

    <NuxtLink
      v-if="signedIn"
      to="/monitors/new"
      class="btn btn-primary btn-sm mt-6 h-10 gap-1.5 px-4"
    >
      <AppIcon name="plus" class="size-4" />
      Monitor a website
    </NuxtLink>
    <NuxtLink
      v-else
      :to="{ path: '/login', query: { next: '/monitors' } }"
      class="btn btn-primary btn-sm mt-6 h-10 gap-1.5 px-4"
    >
      <AppIcon name="radio" class="size-4" />
      Sign in to monitor a website
    </NuxtLink>

    <p class="mt-4 text-[11px] leading-relaxed text-base-content/40">
      Public monitors still appear in the catalogue for everyone. This page only lists the monitors
      you own.
    </p>
  </section>
</template>

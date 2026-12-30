<script setup lang="ts">
// A channel panel a signed-out visitor has picked: the form stays with an
// account, so the panel says what signing in adds and offers both ways in.
defineProps<{ channel: string }>()

const route = useRoute()
const loginLink = computed(() => `/login?next=${encodeURIComponent(route.fullPath)}`)
const registerLink = computed(() => `/register?next=${encodeURIComponent(route.fullPath)}`)
</script>

<template>
  <AlertBox tone="info" :title="`Sign in to use ${channel}`" class="guest-lock-box">
    <p>
      {{ channel }} alerts are available with an account. Sign in or create one to add this
      channel, pick components and keep your alerts in one place.
    </p>
    <div class="mt-3 flex flex-wrap items-center gap-2">
      <NuxtLink :to="loginLink" class="btn btn-primary btn-sm">Sign in</NuxtLink>
      <NuxtLink :to="registerLink" class="btn btn-outline btn-sm border-base-300 bg-base-100">
        Create account
      </NuxtLink>
    </div>
  </AlertBox>
</template>

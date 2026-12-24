<script setup lang="ts">
// Same reasoning as the unsubscribe page: the link opens a page that asks, so a
// mail scanner that fetches it cannot spend the token on its own.
definePageMeta({ ssr: false })

useSeoMeta({ title: 'Confirm your email', robots: 'noindex, nofollow' })

const { load } = useAuth()

const route = useRoute()
const token = computed(() => String(route.query.token ?? ''))

const busy = ref(false)
const error = ref('')
const confirmed = ref(false)

async function confirm() {
  busy.value = true
  error.value = ''

  try {
    await $fetch('/api/v1/auth/verify', { method: 'POST', body: { token: token.value } })
    confirmed.value = true
    // A signed in visitor's own copy of the account is now out of date.
    await load()
  } catch (err) {
    error.value = apiError(err, 'Could not confirm this address.')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthShell
    icon="mail"
    title="Confirm your email"
    lead="Confirm that this address belongs to you, so we know where to send alerts."
    footnote-relaxed
  >
    <AuthCard>
      <AlertBox v-if="!token" tone="warning" title="This link is incomplete">
        Open the link from the email again.
      </AlertBox>

      <AuthSuccess v-else-if="confirmed" title="Address confirmed">
        <template #body>That address is confirmed. Thank you.</template>
        <template #action>
          <NuxtLink
            to="/services"
            class="mt-3 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
          >
            All services
            <AppIcon name="arrow-right" class="size-3.5" />
          </NuxtLink>
        </template>
      </AuthSuccess>

      <template v-else>
        <div class="flex items-start gap-3">
          <span class="grid size-9 shrink-0 place-items-center rounded-xl bg-success-soft text-success">
            <AppIcon name="check" class="size-4" />
          </span>
          <div>
            <p class="text-sm font-semibold">The link works once.</p>
            <p class="mt-1 text-xs leading-relaxed text-base-content/50">
              Confirming tells us the address is yours, and alerts will arrive there. If it
              expires, request another one from the sign in page.
            </p>
          </div>
        </div>

        <p v-if="error" role="alert" class="field-error mt-3">{{ error }}</p>

        <div class="mt-4 flex flex-wrap gap-2">
          <button
            type="button"
            class="btn btn-primary btn-sm h-9 gap-1.5"
            :disabled="busy"
            @click="confirm"
          >
            <span v-if="busy" class="loading loading-spinner loading-xs" />
            Confirm this address
            <AppIcon name="arrow-right" class="size-3.5" />
          </button>
          <NuxtLink
            to="/login"
            class="btn btn-outline btn-sm h-9 gap-1.5 border-base-300 bg-base-100"
          >
            Back to sign in
          </NuxtLink>
        </div>
      </template>
    </AuthCard>

    <template #footnote>
      Wrong address?
      <NuxtLink to="/register" class="underline hover:text-primary">Create a new account</NuxtLink>
      or
      <NuxtLink to="/login" class="underline hover:text-primary">sign in</NuxtLink>.
    </template>
  </AuthShell>
</template>

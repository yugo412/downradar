<script setup lang="ts">
definePageMeta({ ssr: false })

useSeoMeta({ title: 'Reset your password', robots: 'noindex, nofollow' })

const email = ref('')
const busy = ref(false)
const error = ref('')
const sent = ref(false)

async function submit() {
  busy.value = true
  error.value = ''

  try {
    await $fetch('/api/v1/auth/forgot', { method: 'POST', body: { email: email.value.trim() } })
    sent.value = true
  } catch (err) {
    error.value = apiError(err, 'Could not ask for a reset link.')
  } finally {
    busy.value = false
  }
}

function backToForm() {
  sent.value = false
  error.value = ''
}
</script>

<template>
  <AuthShell
    title="Forgot your password?"
    lead="Enter the email on your account and we will send a reset link. It expires in an hour."
  >
    <AuthCard>
      <AuthSuccess v-if="sent" title="Check your inbox">
        <template #body>
          If an account uses that address, a reset link is on its way. It works once and expires
          in an hour.
        </template>
        <template #action>
          <button
            type="button"
            class="mt-3 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
            @click="backToForm"
          >
            Use a different address
            <AppIcon name="arrow-right" class="size-3.5" />
          </button>
        </template>
      </AuthSuccess>

      <template v-else>
        <form class="space-y-3.5" @submit.prevent="submit">
          <label class="block text-xs font-semibold text-base-content/65" for="forgot-email">
            Email
            <input
              id="forgot-email"
              v-model="email"
              type="email"
              class="input mt-1.5 h-10 w-full text-sm"
              placeholder="you@example.com"
              required
              autocomplete="email"
              autofocus
            />
          </label>

          <p v-if="error" role="alert" class="field-error">{{ error }}</p>

          <button type="submit" class="btn btn-primary h-10 w-full" :disabled="busy">
            <span v-if="busy" class="loading loading-spinner loading-sm" />
            Send reset link
          </button>
        </form>

        <div class="mt-4 text-center text-xs">
          <NuxtLink to="/login" class="font-semibold text-primary hover:underline">
            Back to sign in
          </NuxtLink>
        </div>
      </template>
    </AuthCard>

    <template #footnote>
      Remembered it?
      <NuxtLink to="/login" class="underline hover:text-primary">Back to sign in</NuxtLink>.
    </template>
  </AuthShell>
</template>

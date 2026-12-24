<script setup lang="ts">
// The link in the email opens this page rather than setting the password by
// itself: mail clients and scanners fetch the links they are sent, and a link
// that acted on a fetch would spend itself before its owner saw it.
definePageMeta({ ssr: false })

useSeoMeta({ title: 'Choose a new password', robots: 'noindex, nofollow' })

const { load } = useAuth()

const route = useRoute()
const token = computed(() => String(route.query.token ?? ''))

const password = ref('')
const confirmation = ref('')
const busy = ref(false)
const error = ref('')
const done = ref(false)

const mismatch = computed(
  () => confirmation.value !== '' && confirmation.value !== password.value,
)

async function submit() {
  if (mismatch.value) {
    error.value = 'The two passwords do not match.'
    return
  }

  busy.value = true
  error.value = ''

  try {
    await $fetch('/api/v1/auth/reset', {
      method: 'POST',
      body: { token: token.value, password: password.value },
    })
    done.value = true
    // The reset ended every session, so the browser's copy of the account is
    // stale until it asks again.
    await load()
  } catch (err) {
    error.value = apiError(err, 'Could not set the new password.')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthShell
    title="Set a new password"
    lead="Choose a new password for your account. You can use it the next time you sign in."
  >
    <AuthCard>
      <AlertBox v-if="!token" tone="warning" title="This link is incomplete">
        Open the reset link from the email again.
      </AlertBox>

      <AuthSuccess v-else-if="done" title="Password updated">
        <template #body>
          Your new password is ready. Sign in with it to continue.
        </template>
        <template #action>
          <NuxtLink
            to="/login"
            class="mt-3 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
          >
            Go to sign in
            <AppIcon name="arrow-right" class="size-3.5" />
          </NuxtLink>
        </template>
      </AuthSuccess>

      <form v-else class="space-y-3.5" @submit.prevent="submit">
        <PasswordInput
          v-model="password"
          label="New password"
          autocomplete="new-password"
          minlength="8"
          required
          autofocus
        >
          <span class="mt-1 block text-[11px] font-normal text-base-content/40">
            At least 8 characters.
          </span>
        </PasswordInput>

        <PasswordInput
          v-model="confirmation"
          label="Confirm new password"
          autocomplete="new-password"
          minlength="8"
          :invalid="mismatch"
          required
        />

        <p v-if="mismatch || error" role="alert" class="field-error">
          {{ mismatch ? 'The two passwords do not match.' : error }}
        </p>

        <button
          type="submit"
          class="btn btn-primary h-10 w-full"
          :disabled="busy || mismatch"
        >
          <span v-if="busy" class="loading loading-spinner loading-sm" />
          Update password
        </button>
      </form>

      <div class="mt-4 text-center text-xs">
        <NuxtLink to="/login" class="font-semibold text-primary hover:underline">
          Back to sign in
        </NuxtLink>
      </div>
    </AuthCard>
  </AuthShell>
</template>

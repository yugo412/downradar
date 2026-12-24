<script setup lang="ts">
definePageMeta({ ssr: false })

useSeoMeta({ title: 'Create an account', robots: 'noindex, nofollow' })

const { register } = useAuth()
const { providers, load: loadProviders } = useAuthProviders()

onMounted(loadProviders)

const name = ref('')
const email = ref('')
const password = ref('')
const busy = ref(false)
const error = ref('')

async function submit() {
  busy.value = true
  error.value = ''

  try {
    await register(name.value, email.value, password.value)
    await navigateTo('/')
  } catch (err) {
    error.value = apiError(err, 'Could not create the account.')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthShell
    title="Create an account"
    lead="An account lets you get alerts when a service changes. It is free, and there is no newsletter."
    footnote-relaxed
  >
    <AuthCard>
      <AuthSocial :providers="providers" />

      <form class="space-y-3.5" @submit.prevent="submit">
        <label class="block text-xs font-semibold text-base-content/65" for="register-name">
          Name
          <input
            id="register-name"
            v-model="name"
            type="text"
            class="input mt-1.5 h-10 w-full text-sm"
            placeholder="Your name"
            required
            autocomplete="name"
            autofocus
          />
        </label>

        <label class="block text-xs font-semibold text-base-content/65" for="register-email">
          Email
          <input
            id="register-email"
            v-model="email"
            type="email"
            class="input mt-1.5 h-10 w-full text-sm"
            placeholder="you@example.com"
            required
            autocomplete="email"
          />
          <span class="mt-1 block text-[11px] font-normal text-base-content/40">
            We send a link to it to confirm the address is yours.
          </span>
        </label>

        <PasswordInput
          v-model="password"
          label="Password"
          autocomplete="new-password"
          minlength="8"
          required
        >
          <span class="mt-1 block text-[11px] font-normal text-base-content/40">
            At least 8 characters.
          </span>
        </PasswordInput>

        <p v-if="error" role="alert" class="field-error">{{ error }}</p>

        <button type="submit" class="btn btn-primary h-10 w-full" :disabled="busy">
          <span v-if="busy" class="loading loading-spinner loading-sm" />
          Create account
        </button>
      </form>

      <p class="mt-4 text-center text-xs text-base-content/45">
        Already have an account?
        <NuxtLink to="/login" class="font-semibold text-base-content/75 hover:text-primary">
          Sign in
        </NuxtLink>
      </p>
    </AuthCard>

    <template #footnote>
      Already use a social login?
      <NuxtLink to="/login" class="underline hover:text-primary">Sign in instead</NuxtLink>.
    </template>
  </AuthShell>
</template>

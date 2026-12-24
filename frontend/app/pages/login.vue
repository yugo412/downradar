<script setup lang="ts">
definePageMeta({ ssr: false })

useSeoMeta({ title: 'Sign in', robots: 'noindex, nofollow' })

const route = useRoute()
const { user, loaded, signIn, sendSignInLink, signInWithLink } = useAuth()
const { providers, load: loadProviders } = useAuthProviders()

const email = ref('')
const password = ref('')
const remember = ref(false)

// A link in the inbox is how somebody signs in by default. The password form is
// one click away, for the people who keep one.
const withPassword = ref(false)

const busy = ref(false)
const error = ref('')
const sent = ref(false)
const sentTo = ref('')

// The token from the email is spent here, in the browser, and not by the fetch a
// mail scanner makes of the link: the page only carries it as far as this form.
const token = computed(() => String(route.query.token ?? ''))
const linkState = ref<'idle' | 'busy' | 'done' | 'failed'>('idle')

// Only a path inside this site is accepted, so ?next= cannot bounce a freshly
// signed in moderator to another domain.
const next = computed(() => {
  const raw = String(route.query.next ?? '')
  return raw.startsWith('/') && !raw.startsWith('//') ? raw : '/'
})

// The callback sends a failed sign in back here with the reason, because the
// browser only followed a link and a JSON answer would be a dead end.
const oauthError = computed(() => {
  const reason = String(route.query.oauth ?? '')
  if (!reason) return ''
  const name = String(route.query.provider ?? '')
  const label = providers.value.find((p) => p.name === name)?.label ?? 'the provider'
  if (reason === 'refused') return `Signing in with ${label} was cancelled.`
  if (reason === 'disabled') return 'That account cannot sign in.'
  return `Signing in with ${label} did not work. Try again.`
})

onMounted(loadProviders)

// Only reacts to the session arriving, so that signing in does not navigate
// twice: submit() already does it. A link waiting in the address is the
// exception: it may belong to another account than the one this browser has.
watch(
  loaded,
  () => {
    if (loaded.value && user.value && !token.value) {
      navigateTo(next.value)
    }
  },
  { immediate: true },
)

onMounted(async () => {
  if (!token.value) return

  linkState.value = 'busy'
  try {
    await signInWithLink(token.value)
    linkState.value = 'done'
    await navigateTo(next.value)
  } catch (err) {
    linkState.value = 'failed'
    error.value = apiError(err, 'That sign in link could not be used.')
  }
})

async function submit() {
  busy.value = true
  error.value = ''

  try {
    if (!withPassword.value) {
      // The page the visitor asked for travels with the link, so following it on
      // a phone still lands where they were going.
      await sendSignInLink(email.value, next.value === '/' ? '' : next.value)
      sentTo.value = email.value.trim()
      sent.value = true
      return
    }

    await signIn(email.value, password.value, remember.value)
    await navigateTo(next.value)
  } catch (err) {
    error.value = apiError(
      err,
      withPassword.value ? 'Could not sign in.' : 'Could not send the link.',
    )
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
    title="Sign in"
    lead="Sign in to get alerts when a service changes, or to manage the services you watch."
    footnote-relaxed
  >
    <AuthCard>
      <p v-if="linkState === 'busy'" class="flex items-center gap-2 text-sm opacity-80">
        <span class="loading loading-spinner loading-sm" />
        Signing you in from the link in your email.
      </p>

      <AuthSuccess v-else-if="sent" title="Check your inbox">
        <template #body>
          We sent a sign-in link to <strong class="font-semibold text-base-content">{{ sentTo }}</strong>.
          It works once and expires in 15 minutes.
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
        <p v-if="oauthError" role="alert" class="field-error mb-3">{{ oauthError }}</p>

        <AuthSocial :providers="providers" :next="next" />

        <div v-if="!withPassword">
          <form class="space-y-3.5" @submit.prevent="submit">
            <label class="block text-xs font-semibold text-base-content/65" for="login-email">
              Email
              <input
                id="login-email"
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
              Send the link
            </button>
          </form>

          <div class="mt-4 flex flex-col items-center gap-2 text-xs">
            <button
              type="button"
              class="font-semibold text-primary hover:underline"
              @click="withPassword = true"
            >
              Sign in with a password instead
            </button>
            <p class="text-base-content/45">
              New here?
              <NuxtLink to="/register" class="font-semibold text-base-content/75 hover:text-primary">
                Create an account
              </NuxtLink>
            </p>
          </div>
        </div>

        <div v-else>
          <form class="space-y-3.5" @submit.prevent="submit">
            <label
              class="block text-xs font-semibold text-base-content/65"
              for="login-password-email"
            >
              Email
              <input
                id="login-password-email"
                v-model="email"
                type="email"
                class="input mt-1.5 h-10 w-full text-sm"
                placeholder="you@example.com"
                required
                autocomplete="email"
              />
            </label>

            <PasswordInput
              v-model="password"
              label="Password"
              autocomplete="current-password"
              required
            />

            <label class="flex cursor-pointer items-center gap-2 text-xs text-base-content/55">
              <input
                v-model="remember"
                type="checkbox"
                class="checkbox checkbox-sm checkbox-primary"
                name="remember-password"
              />
              Remember me on this browser
            </label>

            <p v-if="error" role="alert" class="field-error">{{ error }}</p>

            <button type="submit" class="btn btn-primary h-10 w-full" :disabled="busy">
              <span v-if="busy" class="loading loading-spinner loading-sm" />
              Sign in
            </button>
          </form>

          <div class="mt-4 flex flex-col items-center gap-2 text-xs">
            <button
              type="button"
              class="font-semibold text-primary hover:underline"
              @click="withPassword = false"
            >
              Email me a sign in link instead
            </button>
            <NuxtLink to="/forgot" class="text-base-content/55 hover:text-primary">
              Forgot your password?
            </NuxtLink>
            <p class="text-base-content/45">
              New here?
              <NuxtLink to="/register" class="font-semibold text-base-content/75 hover:text-primary">
                Create an account
              </NuxtLink>
            </p>
          </div>
        </div>
      </template>
    </AuthCard>

    <template #footnote>
      By continuing you agree to the
      <NuxtLink to="/terms" class="underline hover:text-primary">terms</NuxtLink>
      and
      <NuxtLink to="/privacy" class="underline hover:text-primary">privacy</NuxtLink>.
    </template>
  </AuthShell>
</template>

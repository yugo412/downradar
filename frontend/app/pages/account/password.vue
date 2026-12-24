<script setup lang="ts">
definePageMeta({ middleware: 'authenticated', ssr: false })

const { user, changePassword } = useAuth()

// An account made through a provider has no password yet, so the screen asks
// for a new one only and the API has nothing to compare. Until the account is
// known, the conservative answer is that there is one to change.
const hasPassword = computed(() => user.value?.hasPassword ?? true)

useSeoMeta({
  title: () => (hasPassword.value ? 'Change password' : 'Set a password'),
  robots: 'noindex, nofollow',
})

const currentPassword = ref('')
const newPassword = ref('')
const confirmation = ref('')
const busy = ref(false)
const error = ref('')
const saved = ref('')
const otherSessionsEnded = ref(0)

const mismatch = computed(
  () => confirmation.value !== '' && confirmation.value !== newPassword.value,
)

function resetForm() {
  currentPassword.value = ''
  newPassword.value = ''
  confirmation.value = ''
  error.value = ''
  saved.value = ''
  otherSessionsEnded.value = 0
}

async function save() {
  if (mismatch.value) return

  const firstPassword = !hasPassword.value
  busy.value = true
  error.value = ''
  saved.value = ''

  try {
    const res = await changePassword(currentPassword.value, newPassword.value)
    otherSessionsEnded.value = res.otherSessionsEnded
    saved.value = firstPassword ? 'Your password was set.' : 'Your password was changed.'
    currentPassword.value = ''
    newPassword.value = ''
    confirmation.value = ''
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AccountShell current="password" label="Password">
    <ClientOnly>
      <div class="mt-5 grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_320px]">
        <AccountCard
          :title="hasPassword ? 'Change password' : 'Set a password'"
          description="Use a password you do not use anywhere else."
        >
          <template #badge>
            <span
              v-if="hasPassword"
              class="badge badge-soft badge-sm"
              :class="hasPassword ? 'badge-success' : 'badge-neutral'"
            >
              Password set
            </span>
            <span v-else class="badge badge-soft badge-neutral badge-sm">No password yet</span>
          </template>

          <form class="p-5" @submit.prevent="save">
            <div
              v-if="error"
              class="alert alert-soft alert-error mb-5 flex items-start gap-3"
              role="alert"
            >
              <AppIcon name="alert-triangle" class="mt-0.5 size-5 shrink-0" />
              <p class="text-sm leading-relaxed">{{ error }}</p>
            </div>

            <div v-if="hasPassword">
              <PasswordInput
                v-model="currentPassword"
                label="Current password"
                autocomplete="current-password"
                required
              />
              <p class="mt-1.5 text-right text-[11px]">
                <NuxtLink to="/forgot" class="font-semibold text-primary hover:underline">
                  Forgot your current password?
                </NuxtLink>
              </p>
            </div>

            <div :class="hasPassword ? 'mt-4' : ''">
              <PasswordInput
                v-model="newPassword"
                label="New password"
                autocomplete="new-password"
                minlength="8"
                required
              >
                <span class="mt-1 block text-[11px] font-normal text-base-content/40">
                  At least 8 characters.
                </span>
              </PasswordInput>
            </div>

            <div class="mt-4">
              <PasswordInput
                v-model="confirmation"
                label="Confirm new password"
                autocomplete="new-password"
                minlength="8"
                :invalid="mismatch"
                required
              >
                <span
                  v-if="mismatch"
                  class="mt-1.5 block text-[11px] font-medium text-error"
                >
                  The two passwords do not match yet.
                </span>
              </PasswordInput>
            </div>

            <div
              v-if="saved"
              class="alert alert-soft alert-success mt-5 flex items-start gap-3"
              role="status"
            >
              <AppIcon name="circle-check" class="mt-0.5 size-5 shrink-0 text-success" />
              <div class="text-sm">
                <p class="font-semibold">{{ saved }}</p>
                <p class="mt-0.5 text-xs leading-relaxed text-base-content/60">
                  <template v-if="otherSessionsEnded > 0">
                    {{ otherSessionsEnded }} other session{{ otherSessionsEnded > 1 ? 's were' : ' was' }}
                    signed out.
                  </template>
                  <template v-else>
                    This browser stays signed in.
                  </template>
                </p>
              </div>
            </div>

            <div
              class="mt-5 flex flex-wrap items-center justify-end gap-2 border-t border-base-300/60 pt-4"
            >
              <button
                type="button"
                class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
                :disabled="busy"
                @click="resetForm"
              >
                Cancel
              </button>
              <button
                type="submit"
                class="btn btn-primary btn-sm h-9 gap-1.5"
                :disabled="busy || mismatch"
              >
                <span v-if="busy" class="loading loading-spinner loading-xs" />
                <AppIcon v-else name="check" class="size-3.5" />
                {{ hasPassword ? 'Update password' : 'Set password' }}
              </button>
            </div>
          </form>
        </AccountCard>

        <aside class="space-y-4">
          <AccountCard title="Password tips" icon="key" compact>
            <ul class="space-y-2.5 px-4 py-3.5 text-[11px] leading-relaxed text-base-content/50">
              <li class="flex gap-2">
                <span class="mt-1.5 size-1 shrink-0 rounded-full bg-success" />
                Use a passphrase that is easy for you to remember and hard for anyone else to guess.
              </li>
              <li class="flex gap-2">
                <span class="mt-1.5 size-1 shrink-0 rounded-full bg-success" />
                Do not reuse a password from another site or share it in chat.
              </li>
              <li class="flex gap-2">
                <span class="mt-1.5 size-1 shrink-0 rounded-full bg-success" />
                A password manager can generate and fill a long random password.
              </li>
            </ul>
          </AccountCard>

          <section class="rounded-2xl border border-base-300/75 bg-base-200/30 p-4">
            <div class="flex items-start gap-2.5">
              <span class="grid size-8 shrink-0 place-items-center rounded-lg bg-base-100 text-base-content/55">
                <AppIcon name="lock" class="size-4" />
              </span>
              <div>
                <h3 class="text-xs font-bold tracking-tight">Account security</h3>
                <p class="mt-1 text-[11px] leading-relaxed text-base-content/50">
                  <template v-if="hasPassword">
                    Your password is one way to sign in. Linked providers are another.
                  </template>
                  <template v-else>
                    This account has no password yet. Setting one keeps another way in.
                  </template>
                </p>
                <NuxtLink
                  to="/account/logins"
                  class="mt-2 inline-flex text-[11px] font-semibold text-primary hover:underline"
                >
                  Review linked logins
                </NuxtLink>
              </div>
            </div>
          </section>
        </aside>
      </div>
    </ClientOnly>
  </AccountShell>
</template>

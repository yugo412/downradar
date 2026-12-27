<script setup lang="ts">
definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Edit profile', robots: 'noindex, nofollow' })

const { user, updateProfile, deleteAccount } = useAuth()

// Staff keep access to the site's own screens, so they cannot remove the account
// that holds it. An account made through a provider has no password yet, and
// there is nothing to confirm a deletion with until one is set.
const isStaff = computed(
  () => user.value?.role === 'admin' || user.value?.role === 'moderator',
)
const hasPassword = computed(() => user.value?.hasPassword ?? true)
const verified = computed(() => Boolean(user.value?.verifiedAt))

const name = ref(user.value?.name ?? '')
const email = ref(user.value?.email ?? '')
const busy = ref(false)
const error = ref('')
const saved = ref(false)

const password = ref('')
const confirming = ref(false)
const removeBusy = ref(false)
const removeError = ref('')

async function save() {
  busy.value = true
  error.value = ''
  saved.value = false

  try {
    await updateProfile(name.value, email.value.trim())
    saved.value = true
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}

// Cancel puts the fields back on the account as the API last answered it.
function resetForm() {
  name.value = user.value?.name ?? ''
  email.value = user.value?.email ?? ''
  error.value = ''
  saved.value = false
}

function askRemove() {
  password.value = ''
  removeError.value = ''
  confirming.value = true
}

function cancelRemove() {
  if (removeBusy.value) return
  confirming.value = false
  removeError.value = ''
  password.value = ''
}

async function removeAccount() {
  if (!password.value || removeBusy.value) return

  removeBusy.value = true
  removeError.value = ''

  try {
    await deleteAccount(password.value)
    confirming.value = false
    await navigateTo('/')
  } catch (err) {
    removeError.value = apiError(err)
  } finally {
    removeBusy.value = false
  }
}
</script>

<template>
  <AccountShell current="profile" label="Profile">
    <ClientOnly>
      <div class="mt-5 grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_320px]">
        <div class="space-y-5">
          <AccountCard
            title="Profile"
            description="The name and email used on your account and in alert emails."
          >
            <template #badge>
              <span
                class="badge badge-soft badge-sm"
                :class="verified ? 'badge-success' : 'badge-warning'"
              >
                {{ verified ? 'Email verified' : 'Email unverified' }}
              </span>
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

              <div class="grid gap-4 sm:grid-cols-2">
                <label class="block text-xs font-semibold text-base-content/65" for="profile-name">
                  Full name
                  <input
                    id="profile-name"
                    v-model="name"
                    type="text"
                    class="input mt-1.5 h-10 w-full text-sm"
                    maxlength="80"
                    required
                    autocomplete="name"
                  />
                  <span class="mt-1 block text-[11px] font-normal text-base-content/40">
                    Shown next to your sessions and actions.
                  </span>
                </label>

                <label class="block text-xs font-semibold text-base-content/65" for="profile-email">
                  Email address
                  <input
                    id="profile-email"
                    v-model="email"
                    type="email"
                    class="input mt-1.5 h-10 w-full text-sm"
                    autocomplete="email"
                    required
                  />
                  <span class="mt-1 block text-[11px] font-normal text-base-content/40">
                    Changing it sends a confirmation link to the new address.
                  </span>
                </label>
              </div>

              <div
                v-if="saved"
                class="alert alert-soft alert-success mt-5 flex items-start gap-3"
                role="status"
              >
                <AppIcon name="circle-check" class="mt-0.5 size-5 shrink-0 text-success" />
                <div class="text-sm">
                  <p class="font-semibold">Profile saved</p>
                  <p class="mt-0.5 text-xs leading-relaxed text-base-content/60">
                    Your name and email were updated.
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
                <button type="submit" class="btn btn-primary btn-sm h-9 gap-1.5" :disabled="busy">
                  <span v-if="busy" class="loading loading-spinner loading-xs" />
                  <AppIcon v-else name="check" class="size-3.5" />
                  Save changes
                </button>
              </div>
            </form>
          </AccountCard>

          <section class="rounded-2xl border border-error/25 bg-error/[0.035] shadow-sm">
            <div class="flex flex-wrap items-start justify-between gap-4 p-5">
              <div class="flex min-w-0 items-start gap-3">
                <span class="grid size-9 shrink-0 place-items-center rounded-xl bg-error/10 text-error">
                  <AppIcon name="trash" class="size-4" />
                </span>
                <div>
                  <h2 class="text-sm font-bold tracking-tight text-error">Delete account</h2>
                  <p class="mt-1 max-w-xl text-xs leading-relaxed text-base-content/50">
                    Permanently remove your profile, alert subscriptions and notification history.
                    This cannot be undone.
                  </p>
                </div>
              </div>

              <button
                type="button"
                class="btn btn-outline btn-sm h-9 shrink-0 border-error/40 bg-base-100 text-error hover:border-error hover:bg-error hover:text-error-content"
                :disabled="isStaff || !hasPassword"
                @click="askRemove"
              >
                Delete account
              </button>
            </div>

            <p v-if="isStaff" class="mx-5 mb-5 text-xs leading-relaxed text-base-content/50">
              Staff accounts cannot delete themselves, so the site always has somebody who can
              manage it.
            </p>
            <p v-else-if="!hasPassword" class="mx-5 mb-5 text-xs leading-relaxed text-base-content/50">
              This account signs in through a provider and has no password yet.
              <NuxtLink to="/account/password" class="font-semibold text-primary hover:underline">
                Set a password
              </NuxtLink>
              first, then come back here to delete the account.
            </p>
          </section>
        </div>

        <aside class="space-y-4">
          <section class="rounded-2xl border border-base-300/75 bg-base-200/30 p-4">
            <div class="flex items-start gap-2.5">
              <span class="grid size-8 shrink-0 place-items-center rounded-lg bg-base-100 text-base-content/55">
                <AppIcon name="lock" class="size-4" />
              </span>
              <div>
                <h3 class="text-xs font-bold tracking-tight">Account security</h3>
                <p class="mt-1 text-[11px] leading-relaxed text-base-content/50">
                  <template v-if="hasPassword">
                    You sign in with a password. Linked providers are another way in.
                  </template>
                  <template v-else>
                    You sign in through a provider. Set a password so you can still get in without it.
                  </template>
                </p>
                <NuxtLink
                  :to="hasPassword ? '/account/logins' : '/account/password'"
                  class="mt-2 inline-flex text-[11px] font-semibold text-primary hover:underline"
                >
                  {{ hasPassword ? 'Review linked logins' : 'Set a password' }}
                </NuxtLink>
              </div>
            </div>
          </section>
        </aside>
      </div>
    </ClientOnly>

    <AccountDialog
      v-if="confirming"
      title="Delete this account?"
      description="This removes your profile, alert subscriptions and notification history. It cannot be undone."
      icon="trash"
      @close="cancelRemove"
    >
      <div class="alert alert-soft alert-warning flex items-start gap-3" role="note">
        <AppIcon name="info" class="mt-0.5 size-5 shrink-0" />
        <p class="text-xs leading-relaxed text-base-content/60">
          Your account and everything it holds are removed for good. Services you added stay in
          the catalogue without your name attached.
        </p>
      </div>

      <div class="mt-4">
        <PasswordInput
          v-model="password"
          label="Password"
          autocomplete="current-password"
          autofocus
          required
          @keydown.enter.prevent="removeAccount"
        />
        <p class="mt-1 block text-[11px] text-base-content/40">
          Confirm the deletion with the password on this account.
        </p>
      </div>

      <p v-if="removeError" role="alert" class="field-error mt-3">{{ removeError }}</p>

      <template #actions>
        <button
          type="button"
          class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
          :disabled="removeBusy"
          @click="cancelRemove"
        >
          Cancel
        </button>
        <button
          type="button"
          class="btn btn-error btn-sm h-9 gap-1.5"
          :disabled="removeBusy || !password"
          @click="removeAccount"
        >
          <span v-if="removeBusy" class="loading loading-spinner loading-xs" />
          <AppIcon v-else name="trash" class="size-3.5" />
          Delete account
        </button>
      </template>
    </AccountDialog>
  </AccountShell>
</template>

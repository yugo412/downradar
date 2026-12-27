<script setup lang="ts">
import type { LinkedLogin } from '~/types/api'

definePageMeta({ middleware: 'authenticated', ssr: false })

useSeoMeta({ title: 'Linked logins', robots: 'noindex, nofollow' })

const route = useRoute()
const { user } = useAuth()

const providers = ref<LinkedLogin[]>([])
const hasPassword = ref(user.value?.hasPassword ?? true)
const loading = ref(true)
const error = ref('')
const notice = ref('')

const removing = ref<LinkedLogin | null>(null)
const removeBusy = ref(false)
const removeError = ref('')

const connectedCount = computed(() => providers.value.filter((p) => p.connected).length)

const providerLabel = computed(() => {
  const name = String(route.query.provider ?? '')
  return providers.value.find((p) => p.name === name)?.label ?? 'the provider'
})

const linkedNotice = computed(() => {
  const name = String(route.query.linked ?? '')
  if (!name) return ''
  return `${providers.value.find((p) => p.name === name)?.label ?? name} is now connected.`
})

const linkError = computed(() => {
  const reason = String(route.query.oauth ?? '')
  if (!reason) return ''
  if (reason === 'refused') return `Connecting ${providerLabel.value} was cancelled.`
  if (reason === 'taken') {
    return `That ${providerLabel.value} account is already connected to another DownRadar account, so it was not added here.`
  }
  if (reason === 'address') {
    return `${providerLabel.value} did not give an email address that can be used here.`
  }
  if (reason === 'session') {
    return 'Your session ended before the login could be connected. Try again.'
  }
  return `Connecting ${providerLabel.value} did not work. Try again.`
})

const shownError = computed(() => error.value || linkError.value)
const shownNotice = computed(() => notice.value || linkedNotice.value)

async function load() {
  loading.value = true
  try {
    const res = await $fetch<{ hasPassword: boolean; providers: LinkedLogin[] }>(
      '/api/v1/auth/logins',
    )
    providers.value = res.providers ?? []
    hasPassword.value = res.hasPassword
  } catch (err) {
    error.value = apiError(err, 'Could not load the logins connected to this account.')
  } finally {
    loading.value = false
  }
}

onMounted(load)

function connectURL(name: string) {
  return `/api/v1/auth/${encodeURIComponent(name)}/link`
}

// A provider can go when a password remains, or when another provider does.
function canRemove(provider: LinkedLogin) {
  return hasPassword.value || connectedCount.value > 1
}

function askRemove(provider: LinkedLogin) {
  removeError.value = ''
  removing.value = provider
}

function cancelRemove() {
  if (removeBusy.value) return
  removing.value = null
  removeError.value = ''
}

async function removeLogin() {
  if (!removing.value) return

  const provider = removing.value
  removeBusy.value = true
  removeError.value = ''

  try {
    await $fetch(`/api/v1/auth/logins/${encodeURIComponent(provider.name)}`, {
      method: 'DELETE',
    })
    provider.connected = false
    provider.email = ''
    provider.username = ''
    notice.value = `${provider.label} was disconnected.`
    removing.value = null
  } catch (err) {
    removeError.value = apiError(err, `Could not disconnect ${provider.label}.`)
  } finally {
    removeBusy.value = false
  }
}
</script>

<template>
  <AccountShell current="logins" label="Linked logins">
    <ClientOnly>
      <div
        v-if="shownError"
        class="alert alert-soft alert-error mt-5 flex items-start gap-3"
        role="alert"
      >
        <AppIcon name="alert-triangle" class="mt-0.5 size-5 shrink-0" />
        <p class="text-sm leading-relaxed">{{ shownError }}</p>
      </div>
      <div
        v-if="shownNotice"
        class="alert alert-soft alert-success mt-5 flex items-start gap-3"
        role="status"
      >
        <AppIcon name="circle-check" class="mt-0.5 size-5 shrink-0 text-success" />
        <p class="text-sm leading-relaxed">{{ shownNotice }}</p>
      </div>
    </ClientOnly>

    <ClientOnly>
      <div class="mt-5">
        <AccountCard
          title="Linked logins"
          description="Connect an OAuth account to sign in without typing your password."
        >
          <template #badge>
            <span class="badge badge-soft badge-primary badge-sm">
              {{ connectedCount }} connected
            </span>
          </template>

          <div v-if="loading" class="flex justify-center px-5 py-12">
            <span class="loading loading-spinner" />
          </div>

          <div v-else-if="!providers.length && !error" class="px-5 py-12 text-center">
            <span class="mx-auto grid size-12 place-items-center rounded-2xl bg-base-200 text-base-content/35">
              <AppIcon name="link" class="size-6" />
            </span>
            <h3 class="mt-4 text-sm font-bold tracking-tight">No provider sign in is configured</h3>
            <p class="mx-auto mt-1 max-w-sm text-xs leading-relaxed text-base-content/50">
              A social login appears here once this site has one configured.
            </p>
          </div>

          <template v-else-if="providers.length">
            <div class="hidden overflow-x-auto md:block">
              <table class="min-w-full text-left text-sm">
                <thead
                  class="border-b border-base-300/70 bg-base-200/30 text-[10px] font-bold uppercase tracking-[0.08em] text-base-content/40"
                >
                  <tr>
                    <th class="px-4 py-2.5">Provider</th>
                    <th class="px-4 py-2.5">Account</th>
                    <th class="px-4 py-2.5">Status</th>
                    <th class="px-4 py-2.5 text-right">Action</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-base-300/55">
                  <tr v-for="p in providers" :key="p.name">
                    <td class="px-4 py-3.5">
                      <div class="flex items-center gap-3">
                        <span
                          class="grid size-8 shrink-0 place-items-center rounded-lg border border-base-300/70 bg-base-100"
                        >
                          <ProviderIcon :name="p.name" class="size-[18px]" />
                        </span>
                        <div>
                          <p class="text-sm font-semibold">{{ p.label }}</p>
                          <p class="mt-0.5 text-[11px] text-base-content/40">
                            {{ p.connected ? 'OAuth login' : 'OAuth login, not linked' }}
                          </p>
                        </div>
                      </div>
                    </td>
                    <td class="px-4 py-3.5 font-mono text-[11px] text-base-content/60">
                      <template v-if="p.connected">{{ p.username || p.email || 'No username' }}</template>
                      <template v-else>Not connected</template>
                    </td>
                    <td class="px-4 py-3.5">
                      <span
                        class="badge badge-soft badge-sm"
                        :class="p.connected ? 'badge-success' : 'badge-neutral'"
                      >
                        {{ p.connected ? 'Connected' : 'Not connected' }}
                      </span>
                    </td>
                    <td class="px-4 py-3.5 text-right">
                      <template v-if="p.connected">
                        <button
                          v-if="canRemove(p)"
                          type="button"
                          class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100 text-error hover:border-error hover:bg-error hover:text-error-content"
                          @click="askRemove(p)"
                        >
                          Disconnect
                        </button>
                        <NuxtLink
                          v-else
                          to="/account/password"
                          class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
                        >
                          Set a password
                        </NuxtLink>
                      </template>
                      <a v-else :href="connectURL(p.name)" class="btn btn-primary btn-sm h-9">
                        Connect
                      </a>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <div class="space-y-3 p-4 md:hidden">
              <div
                v-for="p in providers"
                :key="p.name"
                class="rounded-xl border border-base-300/75 p-3.5"
              >
                <div class="flex items-start justify-between gap-3">
                  <div class="flex min-w-0 items-center gap-3">
                    <span
                      class="grid size-8 shrink-0 place-items-center rounded-lg border border-base-300/70 bg-base-100"
                    >
                      <ProviderIcon :name="p.name" class="size-[18px]" />
                    </span>
                    <div class="min-w-0">
                      <p class="text-sm font-semibold">{{ p.label }}</p>
                      <p class="mt-0.5 truncate font-mono text-[11px] text-base-content/50">
                        <template v-if="p.connected">{{ p.username || p.email || 'No username' }}</template>
                        <template v-else>Not connected</template>
                      </p>
                    </div>
                  </div>
                  <span
                    class="badge badge-soft badge-sm shrink-0"
                    :class="p.connected ? 'badge-success' : 'badge-neutral'"
                  >
                    {{ p.connected ? 'Connected' : 'Not connected' }}
                  </span>
                </div>

                <template v-if="p.connected">
                  <button
                    v-if="canRemove(p)"
                    type="button"
                    class="btn btn-outline btn-sm mt-3 h-9 w-full border-base-300 bg-base-100 text-error hover:border-error hover:bg-error hover:text-error-content"
                    @click="askRemove(p)"
                  >
                    Disconnect
                  </button>
                  <NuxtLink
                    v-else
                    to="/account/password"
                    class="btn btn-outline btn-sm mt-3 h-9 w-full border-base-300 bg-base-100"
                  >
                    Set a password
                  </NuxtLink>
                </template>
                <a
                  v-else
                  :href="connectURL(p.name)"
                  class="btn btn-primary btn-sm mt-3 h-9 w-full"
                >
                  Connect
                </a>
              </div>
            </div>

            <div class="p-4">
              <div class="alert alert-soft alert-info flex items-start gap-3" role="note">
                <AppIcon name="shield" class="mt-0.5 size-5 shrink-0" />
                <div class="text-xs leading-relaxed text-base-content/60">
                  <p class="font-semibold text-base-content/75">Keep at least one way to sign in</p>
                  <p class="mt-0.5">
                    <template v-if="hasPassword">
                      Disconnecting a provider removes it as a sign-in method. Your password remains
                      another way in.
                    </template>
                    <template v-else>
                      Disconnecting a provider removes it as a sign-in method. Set a password first
                      so you are not locked out.
                      <NuxtLink
                        to="/account/password"
                        class="font-semibold text-primary hover:underline"
                      >
                        Set a password
                      </NuxtLink>
                    </template>
                  </p>
                </div>
              </div>
            </div>
          </template>
        </AccountCard>

      </div>
    </ClientOnly>

    <AccountDialog
      v-if="removing"
      :title="`Disconnect ${removing.label}?`"
      description="This removes it as a way to sign in. You can connect it again later."
      icon="alert-triangle"
      tone="warning"
      @close="cancelRemove"
    >
      <div class="alert alert-soft alert-warning flex items-start gap-3" role="note">
        <AppIcon name="info" class="mt-0.5 size-5 shrink-0" />
        <p class="text-xs leading-relaxed text-base-content/60">
          <template v-if="hasPassword">
            Your password remains another way into the account.
          </template>
          <template v-else>
            Make sure you have a password set before disconnecting your only login method.
          </template>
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
          :disabled="removeBusy"
          @click="removeLogin"
        >
          <span v-if="removeBusy" class="loading loading-spinner loading-xs" />
          <AppIcon v-else name="link" class="size-3.5" />
          Disconnect
        </button>
      </template>
    </AccountDialog>
  </AccountShell>
</template>

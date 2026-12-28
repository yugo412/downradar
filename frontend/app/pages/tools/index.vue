<script setup lang="ts">
definePageMeta({ middleware: 'admin', ssr: false })

useSeoMeta({ title: 'Tools', robots: 'noindex, nofollow' })

const title = ref('')
const message = ref('')
const sending = ref(false)
const error = ref('')
const notice = ref('')

async function send() {
  if (sending.value) return

  sending.value = true
  error.value = ''
  notice.value = ''

  try {
    const res = await $fetch<{ recipients: number }>('/api/v1/notifications/broadcast', {
      method: 'POST',
      body: { title: title.value, body: message.value },
    })
    notice.value =
      res.recipients === 1
        ? 'Sent to 1 account.'
        : `Sent to ${res.recipients} accounts.`
    title.value = ''
    message.value = ''
  } catch (err) {
    error.value = apiError(err, 'Could not send the notification.')
  } finally {
    sending.value = false
  }
}
</script>

<template>
  <div>
    <div class="border-b border-base-300/70 bg-base-100/65">
      <div class="mx-auto max-w-7xl px-4 sm:px-6 lg:px-8">
        <nav
          class="breadcrumbs overflow-x-auto py-2.5 text-xs text-base-content/45"
          aria-label="Breadcrumb"
        >
          <ul class="flex items-center gap-1 whitespace-nowrap">
            <li>
              <NuxtLink
                to="/"
                class="inline-flex items-center gap-1.5 transition-colors hover:text-primary"
              >
                <AppIcon name="activity" class="size-3.5" />Overview
              </NuxtLink>
            </li>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li>
              <NuxtLink to="/manage/services" class="transition-colors hover:text-primary">
                Admin
              </NuxtLink>
            </li>
            <li class="text-base-content/20"><AppIcon name="chevron-right" class="size-3.5" /></li>
            <li aria-current="page" class="font-medium text-base-content/70">Tools</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-7 pb-16 sm:px-6 lg:px-8">
      <div class="min-w-0">
        <div class="flex items-center gap-2.5">
          <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
            <AppIcon name="terminal" class="size-5" />
          </span>
          <div>
            <div class="flex flex-wrap items-center gap-2">
              <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
                Tools
              </h1>
              <span class="badge badge-soft badge-primary badge-sm">Admin</span>
            </div>
            <p class="mt-1 max-w-2xl text-sm leading-relaxed text-base-content/50">
              Site-wide notices and management tools. Everything here reaches every account.
            </p>
          </div>
        </div>
      </div>

      <div class="mt-6 grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_18rem]">
        <section
          class="rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6"
          aria-labelledby="broadcast-title"
        >
          <h2 id="broadcast-title" class="text-sm font-bold tracking-tight">
            Broadcast a notification
          </h2>
          <p class="mt-1 text-xs text-base-content/45">
            The notice lands in every account's notification feed and behind the bell.
          </p>

          <AlertBox v-if="error" tone="error" title="Could not complete that request" class="mt-4">
            {{ error }}
          </AlertBox>
          <AlertBox v-if="notice" tone="success" role="status" title="Done" class="mt-4">
            {{ notice }}
          </AlertBox>

          <form class="mt-5 space-y-5" @submit.prevent="send">
            <label class="block text-xs font-semibold text-base-content/65">
              Title
              <input
                v-model="title"
                type="text"
                class="input mt-1.5 h-10 w-full text-sm"
                maxlength="160"
                placeholder="e.g. Scheduled maintenance tonight"
                required
              />
            </label>

            <label class="block text-xs font-semibold text-base-content/65">
              Message
              <textarea
                v-model="message"
                class="textarea mt-1.5 w-full text-sm"
                rows="6"
                maxlength="4000"
                placeholder="What changed, and what account holders should do about it."
                required
              />
            </label>

            <div class="flex flex-wrap items-center justify-between gap-3 border-t border-base-300/70 pt-4">
              <p class="text-[11px] text-base-content/40">
                Every account gets a copy in its own feed.
              </p>
              <button
                type="submit"
                class="btn btn-primary btn-sm h-10 gap-1.5 px-4"
                :disabled="sending || !title.trim() || !message.trim()"
              >
                <span v-if="sending" class="loading loading-spinner loading-sm" />
                <AppIcon v-else name="mail" class="size-3.5" />
                Send broadcast
              </button>
            </div>
          </form>
        </section>

        <aside class="space-y-4">
          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">Who receives it</h2>
            <ul class="mt-3 space-y-2 text-xs leading-relaxed text-base-content/50">
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>Every registered account, staff included.</span>
              </li>
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>Signed-out visitors never see it.</span>
              </li>
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>It stays in each feed until that person clears it.</span>
              </li>
            </ul>
          </div>

          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">Checking the stack?</h2>
            <p class="mt-1 text-xs leading-relaxed text-base-content/50">
              The healthcheck sends a real test email, pings Redis and lists which variables this
              deployment sets.
            </p>
            <NuxtLink
              to="/tools/healthcheck"
              class="mt-3 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
            >
              Open healthcheck
            </NuxtLink>
          </div>

          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">Need the table?</h2>
            <p class="mt-1 text-xs leading-relaxed text-base-content/50">
              Search, filter and edit the catalogue from the admin table.
            </p>
            <NuxtLink
              to="/manage/services"
              class="mt-3 inline-flex items-center gap-1 text-xs font-semibold text-primary hover:underline"
            >
              Open admin table
            </NuxtLink>
          </div>
        </aside>
      </div>
    </div>
  </div>
</template>

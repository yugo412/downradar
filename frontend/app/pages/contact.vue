<script setup lang="ts">
definePageMeta({ ssr: false })

useSeoMeta({
  title: 'Contact',
  description: 'Send a question, a correction or a service to add to the people who run DownRadar.',
})

const { user } = useAuth()

const name = ref('')
const email = ref('')
const subject = ref('')
const body = ref('')
const busy = ref(false)
const error = ref('')
const sent = ref(false)

const subjects = [
  'Suggest a service',
  'Correction to a status page',
  'Alert or account help',
  'API or MCP question',
  'Something else',
]

// A signed in visitor almost always wants to write from their own address, so
// the form is filled in for them. Anything already typed is left alone.
watch(
  user,
  (u) => {
    if (!u) return
    if (!name.value) name.value = u.name
    if (!email.value) email.value = u.email
  },
  { immediate: true },
)

async function submit() {
  busy.value = true
  error.value = ''

  try {
    await $fetch('/api/v1/contact', {
      method: 'POST',
      body: {
        name: name.value.trim(),
        email: email.value.trim(),
        subject: subject.value.trim(),
        body: body.value.trim(),
      },
    })
    sent.value = true
  } catch (err) {
    error.value = apiError(err, 'Could not send the message.')
  } finally {
    busy.value = false
  }
}

// Sending another starts from a clean message but keeps the address the reply
// should go to.
function sendAnother() {
  sent.value = false
  subject.value = ''
  body.value = ''
  error.value = ''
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
            <li aria-current="page" class="font-medium text-base-content/70">Contact</li>
          </ul>
        </nav>
      </div>
    </div>

    <div class="mx-auto max-w-7xl px-4 pt-8 pb-16 sm:px-6 lg:px-8">
      <div class="max-w-2xl">
        <div class="flex items-center gap-2.5">
          <span class="grid size-10 place-items-center rounded-xl bg-primary/10 text-primary">
            <AppIcon name="mail" class="size-5" />
          </span>
          <div>
            <h1 class="text-[1.75rem] leading-tight font-bold tracking-[-0.03em] sm:text-3xl">
              Contact
            </h1>
            <p class="mt-1 text-sm text-base-content/50">
              Questions, corrections, or a service we should watch? Send a note.
            </p>
          </div>
        </div>
      </div>

      <div class="mt-6 grid gap-5 lg:grid-cols-[minmax(0,1fr)_18rem]">
        <section class="rounded-2xl border border-base-300 bg-base-100 p-5 shadow-sm sm:p-6">
          <div v-if="sent" class="alert alert-soft alert-success flex items-start gap-4" role="status">
            <AppIcon name="circle-check" class="mt-0.5 size-6 shrink-0 text-success" />
            <div class="flex min-w-0 flex-col gap-1">
              <h2 class="text-lg font-semibold">Message sent</h2>
              <p class="text-sm leading-relaxed text-base-content/60">
                Thanks, your note is on its way. We usually reply within two working days to the
                address you gave.
              </p>
              <button
                type="button"
                class="mt-2 self-start text-xs font-semibold text-primary hover:underline"
                @click="sendAnother"
              >
                Send another message
              </button>
            </div>
          </div>

          <form v-else class="space-y-4" @submit.prevent="submit">
            <div class="grid gap-4 sm:grid-cols-2">
              <label class="block text-xs font-semibold text-base-content/65">
                Name
                <input
                  v-model="name"
                  type="text"
                  class="input mt-1.5 h-10 w-full text-sm"
                  placeholder="Your name"
                  maxlength="100"
                  autocomplete="name"
                  required
                  autofocus
                />
              </label>

              <label class="block text-xs font-semibold text-base-content/65">
                Email
                <input
                  v-model="email"
                  type="email"
                  class="input mt-1.5 h-10 w-full text-sm"
                  placeholder="you@example.com"
                  autocomplete="email"
                  required
                />
              </label>
            </div>

            <label class="block text-xs font-semibold text-base-content/65">
              Subject
              <select
                v-model="subject"
                class="select mt-1.5 h-10 w-full text-sm"
                required
              >
                <option value="" disabled>Choose a subject</option>
                <option v-for="option in subjects" :key="option" :value="option">
                  {{ option }}
                </option>
              </select>
            </label>

            <label class="block text-xs font-semibold text-base-content/65">
              Message
              <textarea
                v-model="body"
                rows="6"
                class="textarea mt-1.5 w-full text-sm"
                placeholder="Tell us what you need."
                maxlength="5000"
                required
              />
            </label>

            <p v-if="error" role="alert" class="field-error">{{ error }}</p>

            <div class="flex flex-wrap items-center gap-2">
              <button type="submit" class="btn btn-primary btn-sm h-10 gap-1.5 px-4" :disabled="busy">
                <span v-if="busy" class="loading loading-spinner loading-xs" />
                Send message
              </button>
              <span class="text-[11px] text-base-content/40">
                We usually reply within two working days.
              </span>
            </div>
          </form>
        </section>

        <aside class="space-y-4">
          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">Before you write</h2>
            <ul class="mt-3 space-y-2 text-xs leading-relaxed text-base-content/50">
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>For a status error, include the service and region code.</span>
              </li>
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>Suggestions go through review before monitoring starts.</span>
              </li>
              <li class="flex gap-2">
                <AppIcon name="check" class="mt-0.5 size-3.5 shrink-0 text-success" />
                <span>For account or alerts, use the same email you signed in with.</span>
              </li>
            </ul>
          </div>

          <div class="rounded-2xl border border-base-300 bg-base-100 p-4 shadow-sm">
            <h2 class="text-sm font-bold tracking-tight">Faster options</h2>
            <div class="mt-3 space-y-1 text-xs">
              <NuxtLink
                to="/services"
                class="flex items-center justify-between gap-2 rounded-lg px-2 py-1.5 font-medium hover:bg-base-200"
              >
                Browse all services
              </NuxtLink>
              <NuxtLink
                to="/api#api"
                class="flex items-center justify-between gap-2 rounded-lg px-2 py-1.5 font-medium hover:bg-base-200"
              >
                Status API docs
              </NuxtLink>
            </div>
          </div>
        </aside>
      </div>
    </div>
  </div>
</template>

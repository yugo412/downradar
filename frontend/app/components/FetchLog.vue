<script setup lang="ts">
import type { PollRun } from '~/types/api'

const props = withDefaults(
  defineProps<{ slug: string; ownerId?: number; flush?: boolean; monitor?: boolean }>(),
  { flush: false, monitor: false },
)

const { user, canManageServices } = useAuth()

// Staff and the owner of the row, which the API asks for again on its own.
// Stricter than the vendor itself: a public vendor is visible to every signed in
// visitor, and the fetch log is not.
const allowed = computed(
  () => canManageServices.value || (props.ownerId != null && props.ownerId === user.value?.id),
)

const {
  data,
  error,
  pending,
  refresh,
} = useFetch<{ polls: PollRun[]; nextPollAt?: string | null }>(
  () => `/api/v1/services/${props.slug}/polls`,
  { immediate: false },
)

const polls = computed(() => data.value?.polls ?? [])

// A poll for this service is published on the live feed, and the detail page
// uses it to refresh the summary. The fetch log is read from its own endpoint,
// so it follows the same event and reads the new row without a manual reload.
const liveRefresh = ref<ReturnType<typeof setTimeout> | undefined>(undefined)
const liveRefreshing = ref(false)
const liveAgain = ref(false)

async function refreshFromLive() {
  if (!allowed.value) return
  if (liveRefreshing.value) {
    liveAgain.value = true
    return
  }
  liveRefreshing.value = true
  try {
    await refresh()
  } finally {
    liveRefreshing.value = false
    if (liveAgain.value) {
      liveAgain.value = false
      void refreshFromLive()
    }
  }
}

useLiveFeed((event) => {
  if (!allowed.value) return
  if (
    (event.type === 'vendor' && event.slug === props.slug) ||
    event.type === 'resync'
  ) {
    clearTimeout(liveRefresh.value)
    liveRefresh.value = setTimeout(() => {
      liveRefresh.value = undefined
      void refreshFromLive()
    }, 400)
  }
})

onBeforeUnmount(() => clearTimeout(liveRefresh.value))

// When a refused page will be tried again is staff business: the API leaves the
// value out for the owner. It counts down with the same clock the "ago" values
// use, so it moves while the page is open.
const now = useNow()
const { format: formatLocal } = useLocalTime()
const nextPollAt = computed(() => data.value?.nextPollAt ?? null)
const wait = computed(() => {
  if (!canManageServices.value || !nextPollAt.value) return ''
  if (new Date(nextPollAt.value).getTime() <= now.value) return ''
  return timeUntil(nextPollAt.value, now.value)
})

// Who is asking is not known when this mounts: staff learn it once the session
// plugin has run, the owner once the page has the service. The slug is watched
// as well, so moving to another vendor does not leave the old log up.
watch(
  [allowed, () => props.slug],
  () => {
    if (allowed.value) refresh()
  },
  { immediate: true },
)
</script>

<template>
  <section v-if="allowed" :class="flush ? '' : 'mt-10'">
    <div class="overflow-hidden rounded-2xl border border-base-300 bg-base-100 shadow-sm">
      <div class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300/70 px-4 py-3.5 sm:px-5">
        <div class="min-w-0">
          <h2 class="text-sm font-bold tracking-tight">Fetch log</h2>
          <p class="mt-0.5 text-[11px] text-base-content/45">
            Every poll this service answered, newest first.
          </p>
        </div>
        <p
          v-if="wait"
          class="text-xs font-medium text-warning"
          :title="formatLocal(nextPollAt)"
        >
          Refused. Next attempt {{ wait }}.
        </p>
        <p v-else-if="polls.length" class="text-xs font-medium text-base-content/45">
          {{ polls.length }} {{ polls.length === 1 ? 'check' : 'checks' }}
        </p>
      </div>

      <div v-if="error" class="px-5 py-10 text-center text-sm text-error">
        The fetch log could not be loaded.
      </div>

      <div
        v-else-if="!polls.length"
        class="px-6 py-12 text-center text-sm text-base-content/45"
      >
        {{ pending ? 'Loading the fetch log…' : 'Not fetched yet. The first check appears here after the next poll.' }}
      </div>

      <div v-else class="overflow-x-auto">
        <table class="admin-table no-sticky w-full min-w-[36rem] text-left">
          <thead>
            <tr>
              <th scope="col" class="min-w-[9rem]">Fetched</th>
              <th v-if="monitor" scope="col" class="min-w-[8rem]">Component</th>
              <th scope="col" class="min-w-[8rem]">Result</th>
              <th scope="col" class="min-w-[5rem]">HTTP</th>
              <th v-if="!monitor" scope="col" class="min-w-[7rem]">Components</th>
              <th scope="col" class="min-w-[6rem] text-right">Duration</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-base-300/55">
            <tr v-for="run in polls" :key="run.id" class="align-top">
              <td class="whitespace-nowrap">
                <span class="text-xs font-medium text-base-content/70">
                  <LiveAgo :at="run.fetchedAt" />
                </span>
                <div class="mt-0.5 text-[11px] text-base-content/40">
                  <LocalTime :at="run.fetchedAt" />
                </div>
              </td>
              <td v-if="monitor" class="text-xs">
                {{ run.component || 'none' }}
              </td>
              <td>
                <span
                  class="badge badge-soft badge-xs gap-1"
                  :class="run.ok ? 'badge-success' : 'badge-error'"
                >
                  <span class="badge-dot" />{{ run.ok ? 'ok' : 'failed' }}
                </span>
                <div v-if="run.error" class="mt-1 text-[11px] break-all text-error">
                  {{ errorSentence(run.error) }}
                </div>
              </td>
              <td class="text-xs tabular-nums text-base-content/60">{{ run.httpStatus ?? 'none' }}</td>
              <td v-if="!monitor" class="text-xs text-base-content/60">
                <template v-if="run.ok">{{ run.componentsFound }}</template>
                <template v-else>none</template>
                <span
                  v-if="run.unknownStatuses?.length"
                  class="badge badge-soft badge-warning badge-xs ml-2"
                  :title="run.unknownStatuses.join(', ')"
                >
                  {{ run.unknownStatuses.length }} unknown
                </span>
              </td>
              <td class="text-right text-xs tabular-nums text-base-content/60">
                {{ run.durationMs != null ? `${run.durationMs} ms` : 'none' }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>
</template>

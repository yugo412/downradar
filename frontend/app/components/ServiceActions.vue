<script setup lang="ts">
import type { AdminService } from '~/types/api'

const props = defineProps<{
  service: AdminService
  canRemove: boolean
  canPurge: boolean
  // Editing a row is the owner's and the staff's. Moving one between stages and
  // running the detection queue are the staff's.
  canEdit: boolean
  canManage: boolean
  retrying: boolean
  pausing: boolean
  canPin: boolean
  pinning: boolean
  rejecting?: boolean
}>()

const emit = defineEmits<{
  edit: []
  pause: []
  publish: []
  reject: []
  retry: []
  restore: []
  remove: []
  purge: []
  pin: []
}>()

type Action = 'pause' | 'pin' | 'retry' | 'publish' | 'reject' | 'restore' | 'remove' | 'purge'

const open = ref(false)
const trigger = ref<HTMLElement | null>(null)
const menu = ref<HTMLElement | null>(null)

// Where the menu is drawn, against the button it belongs to. It is placed in the
// window rather than in the row, because the table around it scrolls sideways
// inside its own box and a menu inside that box would be cut off on the rows near
// the bottom of the list.
const at = ref({ top: 0, left: 0 })
const MENU_WIDTH = 192

async function place() {
  const button = trigger.value
  if (!button) return

  const rect = button.getBoundingClientRect()
  await nextTick()
  const height = menu.value?.offsetHeight ?? 0
  const below = rect.bottom + 4
  const top =
    height > 0 && below + height > window.innerHeight - 8
      ? Math.max(8, rect.top - height - 4)
      : below

  const widest = window.innerWidth - MENU_WIDTH - 8
  at.value = {
    top: Math.round(top),
    left: Math.round(Math.max(8, Math.min(rect.right - MENU_WIDTH, widest))),
  }
}

function toggle() {
  open.value = !open.value
  if (open.value) place()
}

function close() {
  open.value = false
}

// A menu that floats over the page follows it: a scroll or a resize puts it back
// under its button rather than leaving it behind.
function onKey(event: KeyboardEvent) {
  if (event.key === 'Escape') close()
}

watch(open, (isOpen) => {
  window.removeEventListener('scroll', place, true)
  window.removeEventListener('resize', place)
  window.removeEventListener('keydown', onKey)
  if (!isOpen) return

  window.addEventListener('scroll', place, true)
  window.addEventListener('resize', place)
  window.addEventListener('keydown', onKey)
})

onBeforeUnmount(() => {
  window.removeEventListener('scroll', place, true)
  window.removeEventListener('resize', place)
  window.removeEventListener('keydown', onKey)
})

function run(action: Action) {
  close()
  emit(action)
}

const canPause = computed(() => {
  if (!props.service.active) return false
  if (props.service.kind === 'monitor') {
    return props.canEdit && props.service.status === 'published'
  }
  return (
    props.canManage &&
    (props.service.status === 'published' || props.service.status === 'no_match')
  )
})

const pauseNoun = computed(() => {
  if (props.service.kind === 'monitor') return 'checks'
  return props.service.status === 'no_match' ? 'detection' : 'polling'
})

const pauseTitle = computed(() => {
  if (props.service.kind === 'monitor') {
    return props.service.paused
      ? 'Start scheduled checks again and run one now.'
      : 'Stop scheduled checks and keep the last known state.'
  }
  if (props.service.paused) {
    return props.service.status === 'no_match'
      ? 'Let the hourly detection attempts continue.'
      : 'Start scheduled polls again and refresh its page.'
  }
  return props.service.status === 'no_match'
    ? 'Stop trying to match a profile for this page.'
    : 'Stop scheduled polls and keep the last known state on its page.'
})
const canRetry = computed(
  () =>
    props.service.kind !== 'monitor' &&
    props.canManage &&
    props.service.active &&
    props.service.status === 'no_match',
)
const canPublish = computed(
  () =>
    props.service.kind !== 'monitor' &&
    props.canManage &&
    props.service.active &&
    props.service.status === 'proposed',
)
// Turning a suggestion down is the other half of the same decision, so it sits
// beside Publish rather than behind the edit form.
const canReject = computed(() => canPublish.value)
const canRestore = computed(() => props.canManage && !props.service.active)

// Pinning, pausing, deleting and the stage moves are occasional things a row is
// opened for, so they wait behind one menu. Edit is the one that stays out.
const hasMenu = computed(
  () =>
    canPause.value ||
    props.canPin ||
    canRetry.value ||
    canPublish.value ||
    canReject.value ||
    canRestore.value ||
    props.canPurge ||
    props.service.active,
)
</script>

<template>
  <div class="flex items-center justify-end gap-3 text-xs">
    <!-- Editing is the thing a row is most often opened for, so it stays out
         where it can be found; the rest of what a row can do waits in the menu. -->
    <button v-if="canEdit" type="button" class="link" @click="emit('edit')">Edit</button>

    <div v-if="hasMenu" class="relative">
      <button
        ref="trigger"
        type="button"
        class="btn btn-ghost btn-xs px-1.5"
        aria-haspopup="true"
        :aria-expanded="open"
        :aria-label="`More actions for ${service.name}`"
        @click="toggle"
      >
        <svg class="h-4 w-4" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
          <circle cx="12" cy="5" r="1.7" />
          <circle cx="12" cy="12" r="1.7" />
          <circle cx="12" cy="19" r="1.7" />
        </svg>
      </button>

      <Teleport to="body">

        <div v-if="open" class="fixed inset-0 z-40" @click="close" />

      <ul
        ref="menu"
        v-if="open"
        class="menu fixed z-50 w-48 rounded-box border border-base-300 bg-base-100 p-2 text-xs shadow-lg"
        :style="{ top: `${at.top}px`, left: `${at.left}px` }"
      >
        <li v-if="canPause">
          <button
            type="button"
            :disabled="pausing"
            :title="pauseTitle"
            @click="run('pause')"
          >
            <span v-if="pausing" class="loading loading-spinner loading-xs" />
            {{ service.paused ? 'Resume' : 'Pause' }} {{ pauseNoun }}
          </button>
        </li>

          <li v-if="canPin">
          <button
            type="button"
            :disabled="pinning"
            :title="
              service.pinned
                ? 'Take this service off the top of the board.'
                : 'Put this service above the rest of the board.'
            "
            @click="run('pin')"
          >
            <span v-if="pinning" class="loading loading-spinner loading-xs" />
            {{ service.pinned ? 'Unpin' : 'Pin to top' }}
          </button>
        </li>

          <li v-if="canRetry">
          <button
            type="button"
            :disabled="retrying"
            title="Run the profiles again against this page, for when a new one has been deployed."
            @click="run('retry')"
          >
            <span v-if="retrying" class="loading loading-spinner loading-xs" />
            Retry detection
          </button>
        </li>

          <li v-if="canPublish">
          <button type="button" @click="run('publish')">Publish</button>
        </li>

          <li v-if="canReject">
          <button
            type="button"
            :disabled="rejecting"
            title="Turn this suggestion down without opening it."
            @click="run('reject')"
          >
            <span v-if="rejecting" class="loading loading-spinner loading-xs" />
            Reject
          </button>
        </li>

          <li v-if="canRestore">
          <button type="button" @click="run('restore')">Restore</button>
        </li>

          <li v-if="service.active">
          <button
            type="button"
            class="text-error"
            :disabled="!canRemove"
            :title="
              canRemove
                ? ''
                : service.kind === 'monitor'
                  ? 'Only the owner or staff can remove this monitor'
                  : 'Only an admin can remove a published service'
            "
            @click="run('remove')"
          >
            Delete
          </button>
        </li>

          <li v-if="!service.active && canPurge">
          <button
            type="button"
            class="text-error"
            title="Delete this service and everything it has recorded. This cannot be undone."
            @click="run('purge')"
          >
            Force delete
          </button>
        </li>
      </ul>

      </Teleport>
    </div>
  </div>
</template>

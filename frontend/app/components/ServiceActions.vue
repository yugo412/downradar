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

function run(action: Action) {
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
    <button
      v-if="canEdit"
      type="button"
      class="btn btn-text btn-xs h-7 px-2 text-[11px] font-semibold text-base-content/60 hover:text-primary"
      @click="emit('edit')"
    >
      Edit
    </button>

    <ActionMenu
      v-if="hasMenu"
      :label="`More actions for ${serviceDisplayName(service)}`"
      :width="192"
      :busy="pausing || pinning || retrying || rejecting"
    >
      <button
        v-if="canPause"
        type="button"
        role="menuitem"
        :disabled="pausing"
        :title="pauseTitle"
        @click="run('pause')"
      >
        <AppIcon :name="service.paused ? 'play' : 'pause'" class="size-3.5" />
        {{ service.paused ? 'Resume' : 'Pause' }} {{ pauseNoun }}
      </button>

      <button
        v-if="canPin"
        type="button"
        role="menuitem"
        :disabled="pinning"
        :title="
          service.pinned
            ? 'Take this service off the top of the board.'
            : 'Put this service above the rest of the board.'
        "
        @click="run('pin')"
      >
        <AppIcon name="pin" class="size-3.5" />
        {{ service.pinned ? 'Unpin service' : 'Pin service' }}
      </button>

      <button
        v-if="canRetry"
        type="button"
        role="menuitem"
        :disabled="retrying"
        title="Run the profiles again against this page, for when a new one has been deployed."
        @click="run('retry')"
      >
        <AppIcon name="refresh" class="size-3.5" />
        Retry detection
      </button>

      <button v-if="canPublish" type="button" role="menuitem" @click="run('publish')">
        <AppIcon name="check" class="size-3.5" />
        Publish
      </button>

      <button
        v-if="canReject"
        type="button"
        role="menuitem"
        :disabled="rejecting"
        title="Turn this suggestion down without opening it."
        @click="run('reject')"
      >
        <AppIcon name="x" class="size-3.5" />
        Reject
      </button>

      <button v-if="canRestore" type="button" role="menuitem" @click="run('restore')">
        <AppIcon name="refresh" class="size-3.5" />
        Restore
      </button>

      <div v-if="service.active && (canPause || canPin || canRetry || canPublish || canRestore)" class="admin-action-divider" role="separator" />

      <button
        v-if="service.active"
        type="button"
        role="menuitem"
        class="is-danger"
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
        <AppIcon name="trash" class="size-3.5" />
        Delete
      </button>

      <button
        v-if="!service.active && canPurge"
        type="button"
        role="menuitem"
        class="is-danger"
        title="Delete this service and everything it has recorded. This cannot be undone."
        @click="run('purge')"
      >
        <AppIcon name="trash" class="size-3.5" />
        Force delete
      </button>
    </ActionMenu>
  </div>
</template>

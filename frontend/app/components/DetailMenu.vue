<script setup lang="ts">
const props = defineProps<{
  name: string
  paused: boolean
  pinned: boolean
  canEdit: boolean
  canPause: boolean
  canPin: boolean
  canRemove: boolean
  pauseLabel: string
  pausing?: boolean
  pinning?: boolean
}>()

const emit = defineEmits<{
  edit: []
  pause: []
  pin: []
  remove: []
}>()

type Action = 'edit' | 'pause' | 'pin' | 'remove'

const hasActions = computed(
  () => props.canEdit || props.canPause || props.canPin || props.canRemove,
)

function run(action: Action) {
  emit(action)
}
</script>

<template>
  <ActionMenu
    v-if="hasActions"
    :label="`Actions for ${name}`"
    :width="192"
    :busy="Boolean(pausing || pinning)"
    square="head"
  >
    <button v-if="canEdit" type="button" role="menuitem" @click="run('edit')">
      <AppIcon name="pencil" class="size-3.5" />
      Edit service
    </button>

    <button v-if="canPause" type="button" role="menuitem" :disabled="pausing" @click="run('pause')">
      <AppIcon :name="paused ? 'play' : 'pause'" class="size-3.5" />
      {{ paused ? 'Resume' : 'Pause' }} {{ pauseLabel }}
    </button>

    <button v-if="canPin" type="button" role="menuitem" :disabled="pinning" @click="run('pin')">
      <AppIcon name="pin" class="size-3.5" />
      {{ pinned ? 'Unpin service' : 'Pin service' }}
    </button>

    <div v-if="canRemove && (canEdit || canPause || canPin)" class="admin-action-divider" role="separator" />

    <button v-if="canRemove" type="button" role="menuitem" class="is-danger" @click="run('remove')">
      <AppIcon name="trash" class="size-3.5" />
      Delete
    </button>
  </ActionMenu>
</template>

<script setup lang="ts">
import type { AdminUser } from '~/types/api'

const props = defineProps<{
  user: AdminUser
  me: boolean
}>()

const emit = defineEmits<{
  edit: []
  toggle: []
  remove: []
}>()

function run(action: 'edit' | 'toggle' | 'remove') {
  emit(action)
}
</script>

<template>
  <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
    <button
      type="button"
      class="btn btn-text btn-xs h-7 px-2 text-[11px] font-semibold whitespace-nowrap text-base-content/60 hover:text-primary"
      @click="emit('edit')"
    >
      Edit
    </button>

    <ActionMenu v-if="!props.me" :label="`More actions for ${user.name}`" :width="176">
      <button type="button" role="menuitem" @click="run('edit')">
        <AppIcon name="pencil" class="size-3.5" />
        Edit account
      </button>
      <button type="button" role="menuitem" @click="run('toggle')">
        <AppIcon :name="user.disabledAt ? 'play' : 'pause'" class="size-3.5" />
        {{ user.disabledAt ? 'Enable account' : 'Disable account' }}
      </button>
      <div class="admin-action-divider" role="separator" />
      <button type="button" role="menuitem" class="is-danger" @click="run('remove')">
        <AppIcon name="trash" class="size-3.5" />
        Delete account
      </button>
    </ActionMenu>
  </div>
</template>

<script setup lang="ts">
defineProps<{ name: string }>()

const emit = defineEmits<{
  edit: []
  remove: []
}>()

function run(action: 'edit' | 'remove') {
  emit(action)
}
</script>

<template>
  <ActionMenu :label="`Actions for ${name}`" :width="176" square="head">
    <button type="button" role="menuitem" @click="run('edit')">
      <AppIcon name="pencil" class="size-3.5" />
      Edit group
    </button>
    <div class="admin-action-divider" role="separator" />
    <button type="button" role="menuitem" class="is-danger" @click="run('remove')">
      <AppIcon name="trash" class="size-3.5" />
      Delete group
    </button>
  </ActionMenu>
</template>

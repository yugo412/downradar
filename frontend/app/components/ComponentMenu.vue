<script setup lang="ts">
const props = withDefaults(
  defineProps<{
    name: string
    paused?: boolean
    busy?: boolean
  }>(),
  { paused: false, busy: false },
)

const emit = defineEmits<{
  pause: []
  remove: []
}>()

function run(action: 'pause' | 'remove') {
  emit(action)
}
</script>

<template>
  <ActionMenu :label="`Actions for ${name}`" :width="176" :busy="busy">
    <button type="button" role="menuitem" :disabled="busy" @click="run('pause')">
      <AppIcon :name="paused ? 'play' : 'pause'" class="size-3.5" />
      {{ paused ? 'Resume checks' : 'Pause checks' }}
    </button>
    <div class="admin-action-divider" role="separator" />
    <button type="button" role="menuitem" class="is-danger" @click="run('remove')">
      <AppIcon name="trash" class="size-3.5" />
      Delete
    </button>
  </ActionMenu>
</template>

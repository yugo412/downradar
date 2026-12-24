<script setup lang="ts">
const props = withDefaults(
  defineProps<{
    heading: string
    message: string
    confirmLabel?: string
    busy?: boolean
    error?: string
  }>(),
  { confirmLabel: 'Confirm', busy: false, error: '' },
)

const emit = defineEmits<{
  confirm: []
  cancel: []
}>()
</script>

<template>
  <AppModal :open="true" labelled-by="confirm-dialog-title" size="sm" @close="emit('cancel')">
    <div class="modal-header pb-3">
      <h2 id="confirm-dialog-title" class="text-lg font-semibold">{{ props.heading }}</h2>
    </div>
    <div class="modal-body py-3">
      <p class="text-sm text-base-content/70">{{ props.message }}</p>
      <p v-if="error" role="alert" class="mt-3 text-sm text-error">{{ error }}</p>
    </div>
    <div class="modal-footer border-t border-base-300 pt-4">
      <button type="button" class="btn btn-outline btn-sm border-base-300 bg-base-100" :disabled="busy" @click="emit('cancel')">
        Cancel
      </button>
      <button type="button" class="btn btn-error btn-sm" :disabled="busy" @click="emit('confirm')">
        <span v-if="busy" class="loading loading-spinner loading-xs" />
        {{ confirmLabel }}
      </button>
    </div>
  </AppModal>
</template>

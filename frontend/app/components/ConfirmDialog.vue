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
    <div class="modal-header items-start pb-3">
      <div class="flex min-w-0 items-start gap-3">
        <span class="grid size-9 shrink-0 place-items-center rounded-xl bg-error/10 text-error">
          <AppIcon name="alert-triangle" class="size-4" />
        </span>
        <div class="min-w-0">
          <h2 id="confirm-dialog-title" class="text-base font-bold tracking-tight">
            {{ props.heading }}
          </h2>
        </div>
      </div>
      <button
        type="button"
        class="btn btn-text btn-xs btn-circle h-7 w-7 shrink-0 text-base-content/40"
        aria-label="Close dialog"
        @click="emit('cancel')"
      >
        <AppIcon name="x" class="size-4" />
      </button>
    </div>
    <div class="modal-body py-3">
      <p class="text-sm leading-relaxed text-base-content/60">{{ props.message }}</p>
      <p v-if="error" role="alert" class="field-error mt-3">{{ error }}</p>
    </div>
    <div class="modal-footer border-t border-base-300 pt-4">
      <button
        type="button"
        class="btn btn-outline btn-sm border-base-300 bg-base-100"
        :disabled="busy"
        @click="emit('cancel')"
      >
        Cancel
      </button>
      <button type="button" class="btn btn-error btn-sm gap-1.5" :disabled="busy" @click="emit('confirm')">
        <span v-if="busy" class="loading loading-spinner loading-xs" />
        <AppIcon v-else name="x" class="size-3.5" />
        {{ confirmLabel }}
      </button>
    </div>
  </AppModal>
</template>

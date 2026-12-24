<script setup lang="ts">
// One Save button writes the whole alert, so every channel panel carries the same
// row rather than the page keeping a stray action outside the card.
defineProps<{
  busy?: boolean
  saved?: boolean
  disabled?: boolean
  hint?: string
}>()

const emit = defineEmits<{ save: [] }>()
</script>

<template>
  <div class="mt-5 flex flex-wrap items-center justify-end gap-3">
    <p v-if="hint" class="me-auto text-xs leading-relaxed text-base-content/45">{{ hint }}</p>
    <span v-if="saved" class="text-xs text-success">Saved</span>
    <button
      type="button"
      class="btn btn-primary btn-sm h-10 gap-1.5 px-5"
      :disabled="disabled || busy"
      @click="emit('save')"
    >
      <span v-if="busy" class="loading loading-spinner loading-xs" />
      Save alert
      <AppIcon name="arrow-right" class="size-3.5" />
    </button>
  </div>
</template>

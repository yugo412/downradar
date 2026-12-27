<script setup lang="ts">
import type { AlertField } from '~/types/api'

// A list of name and value pairs, which is how a webhook's headers are written.
// The preview puts an empty name and value above the list with one Add header
// button, and the saved rows sit under it where they can still be edited.
//
// A row left completely empty is dropped by the server, so a screen that leaves
// one behind is not an error.
const props = withDefaults(
  defineProps<{
    label: string
    namePlaceholder: string
    valuePlaceholder: string
    addLabel: string
    // The heading is skipped where the list already sits under one, such as a
    // fieldset that names it. The label is still what the inputs are called.
    showLabel?: boolean
  }>(),
  { showLabel: true },
)

const fields = defineModel<AlertField[]>({ required: true })

const draftName = ref('')
const draftValue = ref('')

function add() {
  if (!draftName.value.trim() && !draftValue.value.trim()) return
  fields.value = [...fields.value, { name: draftName.value, value: draftValue.value }]
  draftName.value = ''
  draftValue.value = ''
}

function remove(index: number) {
  fields.value = fields.value.filter((_, i) => i !== index)
}
</script>

<template>
  <div>
    <p v-if="props.showLabel" class="text-sm font-medium">{{ props.label }}</p>

    <div class="grid gap-2 sm:grid-cols-[1fr_1fr_auto]">
      <input
        v-model="draftName"
        type="text"
        :placeholder="props.namePlaceholder"
        :aria-label="`New ${props.label.toLowerCase()} name`"
        class="input input-bordered h-9 text-sm"
        @keydown.enter.prevent="add"
      >
      <input
        v-model="draftValue"
        type="text"
        :placeholder="props.valuePlaceholder"
        :aria-label="`New ${props.label.toLowerCase()} value`"
        class="input input-bordered h-9 text-sm"
        @keydown.enter.prevent="add"
      >
      <button type="button" class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100" @click="add">
        {{ props.addLabel }}
      </button>
    </div>

    <div v-if="fields.length" class="mt-2 space-y-2">
      <div
        v-for="(field, index) in fields"
        :key="index"
        class="flex items-center gap-2 rounded-lg border border-base-300/80 p-1.5"
      >
        <div class="grid min-w-0 flex-1 gap-1.5 sm:grid-cols-2">
          <input
            v-model="field.name"
            type="text"
            :placeholder="props.namePlaceholder"
            :aria-label="`${props.label} name`"
            class="input input-bordered input-sm min-w-0 text-sm"
          >
          <input
            v-model="field.value"
            type="text"
            :placeholder="props.valuePlaceholder"
            :aria-label="`${props.label} value`"
            class="input input-bordered input-sm min-w-0 text-sm"
          >
        </div>
        <button
          type="button"
          class="btn btn-text btn-xs h-8 w-8 shrink-0 text-base-content/45 hover:text-error"
          :aria-label="`Remove this ${props.label.toLowerCase()}`"
          @click="remove(index)"
        >
          <AppIcon name="x" class="size-3.5" />
        </button>
      </div>
    </div>
  </div>
</template>

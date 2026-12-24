<script setup lang="ts">
import type { GroupPayload, GroupSummary } from '~/types/api'

const props = withDefaults(
  defineProps<{
    initial?: GroupSummary | null
    submitLabel?: string
    busy?: boolean
    error?: string
  }>(),
  { initial: null, submitLabel: 'Save', busy: false, error: '' },
)

const emit = defineEmits<{
  submit: [payload: GroupPayload]
  cancel: []
}>()

const name = ref(props.initial?.name ?? '')
const url = ref(props.initial?.url ?? '')
const logoUrl = ref(props.initial?.logoUrl ?? '')

function onSubmit() {
  emit('submit', {
    name: name.value,
    url: url.value,
    logoUrl: logoUrl.value,
  })
}
</script>

<template>
  <form class="flex flex-col gap-4" @submit.prevent="onSubmit">
    <label class="form-control w-full">
      <span class="label-text mb-1 text-sm font-medium">Group name</span>
      <input
        v-model="name"
        type="text"
        class="input input-bordered w-full"
        placeholder="e.g. Atlassian"
        maxlength="80"
        required
      />
    </label>

    <label class="form-control w-full">
      <span class="label-text mb-1 text-sm font-medium">URL</span>
      <input
        v-model="url"
        type="url"
        class="input input-bordered w-full"
        placeholder="https://www.example.com"
        maxlength="500"
      />
    </label>

    <label class="form-control w-full">
      <span class="label-text mb-1 text-sm font-medium">Logo URL</span>
      <input
        v-model="logoUrl"
        type="url"
        class="input input-bordered w-full"
        placeholder="https://www.example.com/logo.svg"
        maxlength="500"
      />
      <span class="label-text-alt mt-1 opacity-60">
        Shown beside the group on its own page and on the service pages in it.
      </span>
    </label>

    <AlertBox v-if="error" tone="error" title="Could not save the group">
      {{ error }}
    </AlertBox>

    <div class="flex justify-end gap-2">
      <button type="button" class="btn btn-ghost" @click="emit('cancel')">Cancel</button>
      <button type="submit" class="btn btn-primary" :disabled="busy">
        <span v-if="busy" class="loading loading-spinner loading-xs" />
        {{ submitLabel }}
      </button>
    </div>
  </form>
</template>

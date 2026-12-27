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
  <form class="space-y-5" @submit.prevent="onSubmit">
    <div>
      <h2 class="text-sm font-bold tracking-tight">Group details</h2>
      <p class="mt-1 text-xs text-base-content/45">The name people see and where the group lives.</p>
    </div>

    <label class="block text-xs font-semibold text-base-content/65">
      Group name
      <input
        v-model="name"
        type="text"
        class="input mt-1.5 h-10 w-full text-sm"
        placeholder="e.g. Atlassian"
        maxlength="80"
        required
      />
    </label>

    <label class="block text-xs font-semibold text-base-content/65">
      URL
      <input
        v-model="url"
        type="url"
        class="input mt-1.5 h-10 w-full text-sm"
        placeholder="https://www.example.com"
        maxlength="500"
      />
    </label>

    <label class="block text-xs font-semibold text-base-content/65">
      Logo URL
      <input
        v-model="logoUrl"
        type="url"
        class="input mt-1.5 h-10 w-full text-sm"
        placeholder="https://www.example.com/logo.svg"
        maxlength="500"
      />
      <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
        Shown beside the group on its own page and on the service pages in it.
      </span>
    </label>

    <AlertBox v-if="error" tone="error" title="Could not save the group">
      {{ error }}
    </AlertBox>

    <div class="flex flex-wrap items-center gap-2 border-t border-base-300/70 pt-4">
      <button type="submit" class="btn btn-primary btn-sm h-10 gap-1.5 px-4" :disabled="busy">
        <span v-if="busy" class="loading loading-spinner loading-xs" />
        <AppIcon v-else name="check" class="size-3.5" />
        {{ submitLabel }}
      </button>
      <button
        type="button"
        class="btn btn-outline btn-sm h-10 border-base-300 bg-base-100"
        :disabled="busy"
        @click="emit('cancel')"
      >
        Cancel
      </button>
    </div>
  </form>
</template>

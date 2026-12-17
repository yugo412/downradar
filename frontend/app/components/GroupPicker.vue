<script setup lang="ts">
import type { GroupSummary } from '~/types/api'

// The picker is an autocomplete rather than a select: a site can carry a lot of
// groups, and typing a name is the fastest way through them. It sits in the
// service form for staff only, and the API ignores the field for anybody else.
const props = withDefaults(
  defineProps<{ modelValue: number | null; initialName?: string }>(),
  { initialName: '' },
)

const emit = defineEmits<{ 'update:modelValue': [value: number | null] }>()

const groups = ref<GroupSummary[]>([])
const query = ref(props.initialName)
const loading = ref(true)
const error = ref('')

const listId = useId()

const selected = computed(() => groups.value.find((group) => group.id === props.modelValue))
const typed = computed(() => query.value.trim().toLowerCase())
const known = computed(() => groups.value.some((group) => group.name.toLowerCase() === typed.value))
const unmatched = computed(() => typed.value !== '' && !known.value)

// The row arrives with an id and a name; the name fills the field before the
// list has loaded, and the id wins once it has.
watch(
  [groups, () => props.modelValue],
  () => {
    if (selected.value && query.value !== selected.value.name) {
      query.value = selected.value.name
    }
  },
  { immediate: true },
)

function onInput(event: Event) {
  const value = (event.target as HTMLInputElement).value
  query.value = value

  const match = groups.value.find(
    (group) => group.name.toLowerCase() === value.trim().toLowerCase(),
  )
  emit('update:modelValue', match ? match.id : null)
}

function clear() {
  query.value = ''
  emit('update:modelValue', null)
}

onMounted(async () => {
  try {
    const res = await $fetch<{ groups: GroupSummary[] }>('/api/v1/staff/groups')
    groups.value = res.groups
  } catch (err) {
    error.value = apiError(err, 'Could not load the groups.')
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <div class="form-control w-full">
    <span class="label-text mb-1 text-sm font-medium">Group</span>
    <div class="flex items-center gap-2">
      <input
        :value="query"
        type="text"
        class="input input-bordered w-full"
        :list="listId"
        placeholder="Start typing a group name"
        autocomplete="off"
        :disabled="loading"
        @input="onInput"
      />
      <button v-if="modelValue !== null" type="button" class="btn btn-ghost btn-sm" @click="clear">
        Remove
      </button>
    </div>
    <datalist :id="listId">
      <option v-for="group in groups" :key="group.id" :value="group.name" />
    </datalist>
    <span v-if="loading" class="mt-1 text-xs opacity-60">Loading groups…</span>
    <span v-else-if="error" class="mt-1 text-xs text-error">{{ error }}</span>
    <span v-else-if="unmatched" class="mt-1 text-xs text-warning">
      No group matches “{{ query.trim() }}”. Saving will leave this service ungrouped.
    </span>
    <span v-else class="mt-1 text-xs opacity-60">
      Staff only. Clear the field to take the service out of its group.
    </span>
  </div>
</template>

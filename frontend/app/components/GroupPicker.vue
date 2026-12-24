<script setup lang="ts">
import type { GroupSummary } from '~/types/api'

// The picker is an autocomplete rather than a select: a site can carry a lot of
// groups, and typing a name is the fastest way through them. It sits in the
// service form for staff only, and the API ignores the field for anybody else.
const props = withDefaults(
  defineProps<{
    modelValue: number | null
    initialName?: string
    // Creating a group inline uses the staff-only group route.
    canCreate?: boolean
  }>(),
  { initialName: '', canCreate: false },
)

const emit = defineEmits<{ 'update:modelValue': [value: number | null] }>()

type Option =
  | { kind: 'group'; key: string; id: number; name: string }
  | { kind: 'create'; key: 'create'; name: string }
  | { kind: 'clear'; key: 'clear' }

const groups = ref<GroupSummary[]>([])
const query = ref(props.initialName)
const loading = ref(true)
const creating = ref(false)
const loadError = ref('')
const createError = ref('')
const notice = ref('')
const open = ref(false)
const activeIndex = ref(-1)

const root = ref<HTMLElement | null>(null)
const inputId = useId()
const listId = useId()

const selected = computed(() => groups.value.find((group) => group.id === props.modelValue))
const needle = computed(() => query.value.trim())
const typed = computed(() => needle.value.toLowerCase())
const exactMatch = computed(
  () => groups.value.find((group) => group.name.toLowerCase() === typed.value) ?? null,
)
const unmatched = computed(() => typed.value !== '' && !exactMatch.value)
const showCreateHint = computed(() => unmatched.value && !props.canCreate)
const filtered = computed(() => {
  if (!typed.value) return groups.value
  return groups.value.filter(
    (group) =>
      group.name.toLowerCase().includes(typed.value) ||
      group.slug.toLowerCase().includes(typed.value),
  )
})

// Server errors are lower-case fragments, while the field reads as a sentence.
function errorSentence(err: unknown, fallback: string): string {
  const text = apiError(err, fallback).trim()
  if (!text) return fallback
  const sentence = text.charAt(0).toUpperCase() + text.slice(1)
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`
}

function errorStatus(err: unknown): number {
  const value = err as {
    statusCode?: number
    status?: number
    response?: { status?: number }
  }
  return Number(value?.statusCode ?? value?.status ?? value?.response?.status ?? 0)
}

const options = computed<Option[]>(() => {
  const list: Option[] = filtered.value.map((group) => ({
    kind: 'group' as const,
    key: `group-${group.id}`,
    id: group.id,
    name: group.name,
  }))
  if (unmatched.value && props.canCreate) {
    list.push({ kind: 'create', key: 'create', name: needle.value })
  }
  if (props.modelValue !== null || needle.value !== '') {
    list.push({ kind: 'clear', key: 'clear' })
  }
  return list
})

function optionId(index: number) {
  return `${listId}-option-${index}`
}

// The row arrives with an id and a name; the name fills the field before the
// list has loaded, and the id wins once it has.
watch(
  [groups, () => props.modelValue],
  () => {
    if (selected.value && query.value !== selected.value.name) {
      query.value = selected.value.name
      createError.value = ''
    }
  },
  { immediate: true },
)

watch(options, (list) => {
  if (activeIndex.value >= list.length) activeIndex.value = list.length ? list.length - 1 : -1
})

function openList() {
  if (loading.value) return
  open.value = true
  if (activeIndex.value >= options.value.length) activeIndex.value = -1
}

function onInput(event: Event) {
  if (creating.value) return
  const value = (event.target as HTMLInputElement).value
  query.value = value
  createError.value = ''
  notice.value = ''

  const match = groups.value.find(
    (group) => group.name.toLowerCase() === value.trim().toLowerCase(),
  )
  emit('update:modelValue', match ? match.id : null)
  open.value = true
  activeIndex.value = options.value.length ? 0 : -1
}

function chooseGroup(group: GroupSummary) {
  query.value = group.name
  emit('update:modelValue', group.id)
  open.value = false
  activeIndex.value = -1
  createError.value = ''
  notice.value = ''
}

function clearSelection() {
  query.value = ''
  emit('update:modelValue', null)
  open.value = false
  activeIndex.value = -1
  createError.value = ''
  notice.value = ''
}

function chooseOption(option: Option) {
  if (creating.value) return
  if (option.kind === 'group') {
    const group = groups.value.find((item) => item.id === option.id)
    if (group) chooseGroup(group)
    return
  }
  if (option.kind === 'create') {
    void createGroup(option.name)
    return
  }
  clearSelection()
}

async function fetchGroups() {
  const res = await $fetch<{ groups: GroupSummary[] }>('/api/v1/staff/groups')
  groups.value = res.groups
}

async function loadGroups() {
  loading.value = true
  loadError.value = ''
  try {
    await fetchGroups()
  } catch (err) {
    loadError.value = errorSentence(err, 'Could not load the groups.')
  } finally {
    loading.value = false
  }
}

async function createGroup(rawName: string) {
  const name = rawName.trim()
  if (!name || creating.value || !props.canCreate) return

  creating.value = true
  createError.value = ''
  notice.value = ''

  try {
    const res = await $fetch<{ slug: string }>('/api/v1/staff/groups', {
      method: 'POST',
      body: { name, url: '', logoUrl: '' },
    })

    let created = groups.value.find((group) => group.slug === res.slug) ?? null
    if (!created) {
      try {
        await fetchGroups()
        created = groups.value.find((group) => group.slug === res.slug) ?? null
      } catch {
        // The public group page below can still resolve the id if the refresh
        // did not go through.
      }
    }
    if (!created) {
      try {
        const detail = await $fetch<{ group: GroupSummary }>(
          `/api/v1/groups/${encodeURIComponent(res.slug)}`,
        )
        created = detail.group
        groups.value = [...groups.value, created].sort((a, b) => a.name.localeCompare(b.name))
      } catch {
        // Fall through to the message below.
      }
    }
    if (!created) {
      createError.value = 'The group was created, but it could not be selected.'
      return
    }

    query.value = created.name
    emit('update:modelValue', created.id)
    open.value = false
    activeIndex.value = -1
    notice.value = `Created group “${created.name}” and selected it.`
  } catch (err) {
    if (errorStatus(err) === 409) {
      let existing =
        groups.value.find((group) => group.name.toLowerCase() === name.toLowerCase()) ?? null
      if (!existing) {
        try {
          await fetchGroups()
          existing =
            groups.value.find((group) => group.name.toLowerCase() === name.toLowerCase()) ?? null
        } catch {
          // The conflict message below still answers when the list cannot be
          // refreshed.
        }
      }
      if (existing) {
        chooseGroup(existing)
        notice.value = 'That group already exists, so it is selected.'
        return
      }
    }
    createError.value = errorSentence(err, 'Could not create the group.')
  } finally {
    creating.value = false
  }
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    if (!open.value) openList()
    const list = options.value
    if (!list.length) return
    activeIndex.value = activeIndex.value < 0 ? 0 : (activeIndex.value + 1) % list.length
    return
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault()
    if (!open.value) openList()
    const list = options.value
    if (!list.length) return
    activeIndex.value = activeIndex.value <= 0 ? list.length - 1 : activeIndex.value - 1
    return
  }
  if (event.key === 'Enter') {
    if (!open.value) return
    const option = options.value[activeIndex.value]
    if (!option) return
    event.preventDefault()
    chooseOption(option)
    return
  }
  if (event.key === 'Escape') {
    if (!open.value) return
    event.preventDefault()
    event.stopPropagation()
    open.value = false
    activeIndex.value = -1
    return
  }
  if (event.key === 'Tab') {
    open.value = false
    activeIndex.value = -1
  }
}

function onPointerDown(event: PointerEvent) {
  if (!open.value) return
  if (root.value && !root.value.contains(event.target as Node)) {
    open.value = false
    activeIndex.value = -1
  }
}

onMounted(() => {
  document.addEventListener('pointerdown', onPointerDown)
  void loadGroups()
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onPointerDown)
})
</script>

<template>
  <div ref="root" class="form-control w-full">
    <label :for="inputId" class="label-text mb-1 text-sm font-medium">Group</label>
    <div class="relative">
      <input
        :id="inputId"
        :value="query"
        type="text"
        role="combobox"
        class="input input-bordered w-full"
        :class="(query || modelValue !== null) && !creating ? 'pr-10' : ''"
        placeholder="Start typing a group name"
        autocomplete="off"
        maxlength="80"
        aria-autocomplete="list"
        aria-haspopup="listbox"
        :aria-expanded="open"
        :aria-controls="listId"
        :aria-activedescendant="open && activeIndex >= 0 ? optionId(activeIndex) : undefined"
        :aria-invalid="createError ? 'true' : undefined"
        :disabled="loading"
        :readonly="creating"
        @focus="openList"
        @click="openList"
        @input="onInput"
        @keydown="onKeydown"
      />

      <button
        v-if="(query || modelValue !== null) && !creating"
        type="button"
        class="btn btn-ghost btn-xs absolute inset-y-0 right-1 z-10 my-auto"
        aria-label="Remove from group"
        title="Leave ungrouped"
        @click="clearSelection"
      >
        <svg
          class="h-4 w-4"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          aria-hidden="true"
        >
          <line x1="6" y1="6" x2="18" y2="18" />
          <line x1="18" y1="6" x2="6" y2="18" />
        </svg>
      </button>

      <div
        v-if="open && !loading && !loadError"
        :id="listId"
        role="listbox"
        aria-label="Groups"
        class="absolute left-0 right-0 z-30 mt-1 max-h-72 overflow-y-auto rounded-box border border-base-300 bg-base-100 p-1 shadow-lg"
      >
        <p v-if="!options.length && !showCreateHint" class="px-3 py-2 text-sm opacity-70">
          No groups yet.
        </p>
        <button
          v-for="(option, index) in options"
          :id="optionId(index)"
          :key="option.key"
          type="button"
          role="option"
          tabindex="-1"
          class="flex w-full items-center gap-2 rounded-btn px-3 py-2 text-left text-sm"
          :class="[
            index === activeIndex ? 'bg-base-200' : '',
            option.kind === 'group' && option.id === modelValue ? 'font-medium' : '',
          ]"
          :aria-selected="option.kind === 'group' && option.id === modelValue"
          :disabled="creating && option.kind === 'create'"
          @mousedown.prevent
          @mouseenter="activeIndex = index"
          @click="chooseOption(option)"
        >
          <template v-if="option.kind === 'group'">
            <span class="min-w-0 flex-1 truncate">{{ option.name }}</span>
            <span v-if="option.id === modelValue" class="text-primary" aria-hidden="true">✓</span>
          </template>
          <template v-else-if="option.kind === 'create'">
            <span
              v-if="creating"
              class="loading loading-spinner loading-xs"
              aria-hidden="true"
            />
            <span class="min-w-0 flex-1 truncate text-primary">
              {{
                creating ? `Creating group "${option.name}"…` : `Create group "${option.name}"`
              }}
            </span>
          </template>
          <template v-else>
            <span class="min-w-0 flex-1 truncate opacity-70">Leave ungrouped</span>
          </template>
        </button>
        <p v-if="showCreateHint" class="px-3 py-2 text-xs opacity-70">
          Only staff can create groups. Saving will leave this service ungrouped.
        </p>
      </div>
    </div>

    <span v-if="loading" class="mt-1 inline-flex items-center gap-2 text-xs opacity-60">
      <span class="loading loading-spinner loading-xs" aria-hidden="true" />
      Loading groups…
    </span>
    <span v-else-if="loadError" role="alert" class="mt-1 text-xs text-error">
      {{ loadError }}
      <button type="button" class="link link-hover ml-1" @click="loadGroups">Try again</button>
    </span>
    <span v-else-if="createError" role="alert" class="mt-1 text-xs text-error">
      {{ createError }}
    </span>
    <span v-else-if="notice" role="status" class="mt-1 text-xs text-success">{{ notice }}</span>
    <span v-else-if="showCreateHint" class="mt-1 text-xs text-warning">
      Only staff can create groups. Saving will leave this service ungrouped.
    </span>
    <span v-else-if="unmatched" class="mt-1 text-xs opacity-60">
      No group matches “{{ needle }}”. Saving without choosing or creating one leaves this service
      ungrouped.
    </span>
    <span v-else class="mt-1 text-xs opacity-60">
      Staff only. Clear the field or pick “Leave ungrouped” to take the service out of its group.
    </span>
  </div>
</template>

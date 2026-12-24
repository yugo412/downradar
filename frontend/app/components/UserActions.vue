<script setup lang="ts">
import type { AdminUser } from '~/types/api'

const props = defineProps<{
  user: AdminUser
  me: boolean
}>()

const emit = defineEmits<{
  edit: []
  toggle: []
  remove: []
}>()

const open = ref(false)
const trigger = ref<HTMLElement | null>(null)
const menu = ref<HTMLElement | null>(null)
const at = ref({ top: 0, left: 0 })
const MENU_WIDTH = 176

async function place() {
  const button = trigger.value
  if (!button) return

  const rect = button.getBoundingClientRect()
  await nextTick()
  const height = menu.value?.offsetHeight ?? 0
  const below = rect.bottom + 4
  const top =
    height > 0 && below + height > window.innerHeight - 8
      ? Math.max(8, rect.top - height - 4)
      : below

  const widest = window.innerWidth - MENU_WIDTH - 8
  at.value = {
    top: Math.round(top),
    left: Math.round(Math.max(8, Math.min(rect.right - MENU_WIDTH, widest))),
  }
}

function toggle() {
  open.value = !open.value
  if (open.value) place()
}

function close() {
  open.value = false
}

function run(action: 'edit' | 'toggle' | 'remove') {
  close()
  emit(action)
}

function onKey(event: KeyboardEvent) {
  if (event.key === 'Escape') close()
}

watch(open, (isOpen) => {
  window.removeEventListener('scroll', place, true)
  window.removeEventListener('resize', place)
  window.removeEventListener('keydown', onKey)
  if (!isOpen) return
  window.addEventListener('scroll', place, true)
  window.addEventListener('resize', place)
  window.addEventListener('keydown', onKey)
})

onBeforeUnmount(() => {
  window.removeEventListener('scroll', place, true)
  window.removeEventListener('resize', place)
  window.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
    <button
      type="button"
      class="btn btn-text btn-xs h-7 px-2 text-[11px] font-semibold whitespace-nowrap text-base-content/60 hover:text-primary"
      @click="emit('edit')"
    >
      Edit
    </button>

    <template v-if="!props.me">
      <div class="relative">
        <button
          ref="trigger"
          type="button"
          class="btn btn-ghost btn-xs h-7 w-7 px-0"
          aria-haspopup="true"
          :aria-expanded="open"
          :aria-label="`More actions for ${user.name}`"
          @click="toggle"
        >
          <svg class="h-4 w-4" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
            <circle cx="12" cy="5" r="1.7" />
            <circle cx="12" cy="12" r="1.7" />
            <circle cx="12" cy="19" r="1.7" />
          </svg>
        </button>

        <Teleport to="body">

          <div v-if="open" class="fixed inset-0 z-40" @click="close" />

        <ul
          ref="menu"
          v-if="open"
          class="menu fixed z-50 w-44 rounded-box border border-base-300 bg-base-100 p-2 text-xs shadow-lg"
          :style="{ top: `${at.top}px`, left: `${at.left}px` }"
        >
          <li>
            <button type="button" @click="run('edit')">Edit account</button>
          </li>
          <li>
            <button type="button" @click="run('toggle')">
              {{ user.disabledAt ? 'Enable account' : 'Disable account' }}
            </button>
          </li>
          <li>
            <button type="button" class="text-error" @click="run('remove')">
              Delete account
            </button>
          </li>
        </ul>

        </Teleport>
      </div>
    </template>
  </div>
</template>

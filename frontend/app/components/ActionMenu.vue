<script setup lang="ts">
// The kebab menu every admin row and detail header opens. The panel is drawn in
// the window rather than inside the row, because the table around it scrolls
// sideways inside its own box and a menu inside that box would be cut off on the
// rows near the bottom of the list.
const props = withDefaults(
  defineProps<{
    label: string
    width?: number
    busy?: boolean
    disabled?: boolean
    square?: 'row' | 'head'
  }>(),
  { width: 192, busy: false, disabled: false, square: 'row' },
)

const open = ref(false)
const trigger = ref<HTMLElement | null>(null)
const menu = ref<HTMLElement | null>(null)
const at = ref({ top: 0, left: 0 })

async function place() {
  const button = trigger.value
  if (!button) return

  const rect = button.getBoundingClientRect()
  await nextTick()
  const height = menu.value?.offsetHeight ?? 0
  const below = rect.bottom + 6
  const top =
    height > 0 && below + height > window.innerHeight - 8
      ? Math.max(8, rect.top - height - 6)
      : below

  const widest = window.innerWidth - props.width - 8
  at.value = {
    top: Math.round(top),
    left: Math.round(Math.max(8, Math.min(rect.right - props.width, widest))),
  }
}

function toggle() {
  if (props.disabled) return
  open.value = !open.value
  if (open.value) place()
}

function close() {
  open.value = false
}

// A menu that floats over the page follows it: a scroll or a resize puts it back
// under its button rather than leaving it behind.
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
  <div class="relative">
    <button
      ref="trigger"
      type="button"
      class="btn btn-text btn-square text-base-content/45"
      :class="square === 'head' ? 'btn-sm h-9 w-9' : 'btn-xs h-7 w-7'"
      aria-haspopup="menu"
      :aria-expanded="open"
      :aria-label="label"
      :disabled="disabled || busy"
      @click="toggle"
    >
      <span v-if="busy" class="loading loading-spinner loading-xs" />
      <AppIcon v-else name="dots-vertical" class="size-4" />
    </button>

    <Teleport to="body">
      <div v-if="open" class="fixed inset-0 z-40" @click="close" />

      <div
        v-if="open"
        ref="menu"
        class="admin-action-menu"
        role="menu"
        :aria-label="label"
        :style="{ top: `${at.top}px`, left: `${at.left}px`, width: `${width}px` }"
        @click="close"
      >
        <slot :close="close" />
      </div>
    </Teleport>
  </div>
</template>

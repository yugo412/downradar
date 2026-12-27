<script setup lang="ts">
// Shared dialog shell. FlyonUI's modal CSS is used for the panel, header, body
// and footer; the overlay itself is driven by the boolean prop so Vue owns the
// open state and Escape closes it.
const props = withDefaults(
  defineProps<{
    open: boolean
    labelledBy?: string
    size?: 'sm' | 'md' | 'lg' | 'xl'
  }>(),
  { labelledBy: undefined, size: 'md' },
)

const emit = defineEmits<{ close: [] }>()

const sizeClass = computed(() => {
  switch (props.size) {
    case 'sm':
      return 'modal-dialog-sm'
    case 'lg':
      return 'modal-dialog-lg'
    case 'xl':
      return 'modal-dialog-xl'
    default:
      return 'modal-dialog-md'
  }
})

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') emit('close')
}

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <Teleport to="body">
    <div
      v-if="open"
      class="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-base-300/60 p-4"
      role="dialog"
      aria-modal="true"
      :aria-labelledby="labelledBy"
      @click.self="emit('close')"
    >
      <div class="modal-dialog w-full" :class="sizeClass">
        <div class="modal-content">
          <slot />
        </div>
      </div>
    </div>
  </Teleport>
</template>

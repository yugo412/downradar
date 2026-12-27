<script setup lang="ts">
// The dialog the account settings use for a destructive step, drawn as in the
// reviewed preview: an icon tile, a short title and description, the body and
// two actions. Escape and a click on the overlay close it.
const props = withDefaults(
  defineProps<{
    title: string
    description: string
    icon?: string
    tone?: 'error' | 'warning'
  }>(),
  { icon: 'alert-triangle', tone: 'error' },
)

const emit = defineEmits<{ close: [] }>()
const id = useId()

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') emit('close')
}

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <Teleport to="body">
    <div
      class="fixed inset-0 z-[100] grid place-items-center p-4"
      role="dialog"
      aria-modal="true"
      :aria-labelledby="id"
    >
      <div class="absolute inset-0 bg-base-300/60" @click="emit('close')" />

      <div
        class="relative w-full max-w-md rounded-2xl border border-base-300 bg-base-100 p-5 shadow-2xl sm:p-6"
      >
        <div class="flex items-start justify-between gap-3">
          <div class="flex min-w-0 items-start gap-3">
            <span
              class="grid size-9 shrink-0 place-items-center rounded-xl"
              :class="
                props.tone === 'error'
                  ? 'bg-error/10 text-error'
                  : 'bg-warn-soft text-warn-strong'
              "
            >
              <AppIcon :name="props.icon" class="size-4" />
            </span>
            <div class="min-w-0">
              <h2 :id="id" class="text-base font-bold tracking-tight">{{ props.title }}</h2>
              <p class="mt-1 text-xs leading-relaxed text-base-content/50">
                {{ props.description }}
              </p>
            </div>
          </div>
          <button
            type="button"
            class="btn btn-text btn-xs btn-circle text-base-content/40"
            aria-label="Close dialog"
            @click="emit('close')"
          >
            <AppIcon name="x" class="size-4" />
          </button>
        </div>

        <div v-if="$slots.default" class="mt-4">
          <slot />
        </div>

        <div class="mt-5 flex items-center justify-end gap-2">
          <slot name="actions" />
        </div>
      </div>
    </div>
  </Teleport>
</template>

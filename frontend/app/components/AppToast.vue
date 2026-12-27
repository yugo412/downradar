<script setup lang="ts">
// The confirmation pill at the bottom of the window. It is drawn once in app.vue
// and raised through useToast, so it sits above any page's own layout.
const { message, visible } = useToast()
</script>

<template>
  <div
    class="app-toast"
    :class="visible ? 'is-visible' : ''"
    role="status"
    aria-live="polite"
    :aria-hidden="!visible"
  >
    <div
      class="flex items-center gap-2.5 rounded-xl border border-base-300 bg-base-100 px-4 py-2.5 text-sm font-medium text-base-content shadow-xl"
    >
      <span class="grid size-5 shrink-0 place-items-center rounded-full bg-success/12 text-success">
        <AppIcon name="check" class="size-3.5" />
      </span>
      <span>{{ message }}</span>
    </div>
  </div>
</template>

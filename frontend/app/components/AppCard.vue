<script setup lang="ts">
withDefaults(defineProps<{ as?: string; padded?: boolean }>(), {
  as: 'div',
  padded: true,
})
</script>

<template>
  <component
    :is="as"
    class="card border border-base-300 bg-base-100 shadow-sm"
  >
    <div class="card-body" :class="padded ? 'p-5 sm:p-6' : 'p-0'">
      <slot />
    </div>
  </component>
</template>

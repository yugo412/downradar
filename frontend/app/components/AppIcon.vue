<script setup lang="ts">
// Renders one of the local symbols in IconSprite.vue. Sizing and colour come
// from the classes on the svg, so the icon behaves like the preview's <use>.
defineProps<{ name: string }>()
</script>

<template>
  <svg class="icon" aria-hidden="true">
    <use :href="`#i-${name}`" />
  </svg>
</template>

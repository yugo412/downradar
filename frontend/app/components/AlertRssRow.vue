<script setup lang="ts">
// The feed row of the channel list: no switch, since nothing is saved to pause;
// the panel beside it only shows the feed address.
defineProps<{ active: boolean }>()
const emit = defineEmits<{ select: [] }>()
</script>

<template>
  <button
    id="tab-rss"
    type="button"
    class="alert-way"
    :class="{ 'is-active': active }"
    role="tab"
    :aria-selected="active"
    aria-controls="rss"
    @click="emit('select')"
  >
    <span class="alert-way-main alert-way-main-solo">
      <span
        class="alert-way-logo"
        :style="{ '--channel-logo': 'url(/channels/rss.svg)' }"
        aria-hidden="true"
      />
      <span class="min-w-0 flex-1 text-left">RSS/JSON feed</span>
      <span class="shrink-0 text-[10px] font-medium text-base-content/35">No setup</span>
    </span>
  </button>
</template>

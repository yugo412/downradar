<script setup lang="ts">
import type { AccountAlert } from '~/types/api'

defineProps<{
  alert: AccountAlert
  busy?: boolean
}>()

const emit = defineEmits<{
  state: [state: AccountAlert['state']]
  remove: []
}>()
</script>

<template>
  <div class="flex items-center justify-end gap-3 text-xs">
    <!-- Editing is the thing a row is most often opened for, so it stays out
         where it can be found; the rest of what a row can do waits in the menu. -->
    <NuxtLink
      :to="`/alerts/${alert.vendorSlug}`"
      class="btn btn-text btn-xs h-7 px-2 text-[11px] font-semibold text-base-content/60 hover:text-primary"
    >
      Edit
    </NuxtLink>

    <ActionMenu
      :label="`More actions for ${alert.vendorRegion ? `${alert.vendorName} (${alert.vendorRegion})` : alert.vendorName}`"
      :width="176"
      :busy="Boolean(busy)"
    >
      <button
        type="button"
        role="menuitem"
        :disabled="busy"
        @click="emit('state', alert.state === 'active' ? 'paused' : 'active')"
      >
        <AppIcon :name="alert.state === 'active' ? 'pause' : 'play'" class="size-3.5" />
        {{ alert.state === 'active' ? 'Pause' : 'Subscribe' }}
      </button>
      <button
        v-if="alert.state === 'active'"
        type="button"
        role="menuitem"
        :disabled="busy"
        @click="emit('state', 'unsubscribed')"
      >
        <AppIcon name="x" class="size-3.5" />
        Unsubscribe
      </button>
      <div class="admin-action-divider" role="separator" />
      <button
        type="button"
        role="menuitem"
        class="is-danger"
        :disabled="busy"
        @click="emit('remove')"
      >
        <AppIcon name="trash" class="size-3.5" />
        Delete
      </button>
    </ActionMenu>
  </div>
</template>

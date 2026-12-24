<script setup lang="ts">
// One channel in the alert builder's left column. It is the preview's alert-way
// row: icon, name and an On/Off badge. Selecting it opens the panel; pausing a
// channel lives in the panel header, because the badge is what says whether the
// channel is set up at all.
type Channel = 'email' | 'webhook' | 'telegram' | 'slack' | 'discord' | 'teams' | 'lark' | 'ntfy' | 'rss'

const props = defineProps<{
  label: string
  icon: Channel
  active: boolean
  on: boolean
}>()

const emit = defineEmits<{ select: [] }>()

const ICONS: Record<Channel, string> = {
  email: 'mail',
  webhook: 'code',
  telegram: 'radio',
  slack: 'hash',
  discord: 'users',
  teams: 'layers',
  lark: 'layers',
  ntfy: 'zap',
  rss: 'activity',
}

const iconName = computed(() => ICONS[props.icon])
</script>

<template>
  <button
    type="button"
    class="alert-way"
    :class="{ 'is-active': active, 'is-on': on }"
    :id="`tab-${icon}`"
    role="tab"
    :aria-selected="active"
    :aria-controls="`way-${icon}`"
    @click="emit('select')"
  >
    <AppIcon
      :name="iconName"
      class="size-4"
      :class="active ? 'text-primary' : 'text-base-content/45'"
    />
    <span class="min-w-0 flex-1 text-left">{{ label }}</span>
    <span
      class="alert-way-state badge badge-soft badge-xs"
      :class="on ? 'badge-success' : 'badge-secondary'"
    >
      {{ on ? 'On' : 'Off' }}
    </span>
  </button>
</template>

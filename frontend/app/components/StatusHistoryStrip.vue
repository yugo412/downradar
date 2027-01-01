<script setup lang="ts">
import type { StatusHistoryDay } from '~/types/api'

const props = withDefaults(
  defineProps<{
    days: StatusHistoryDay[]
    name: string
    loading?: boolean
  }>(),
  { loading: false },
)

const hasDays = computed(() => props.days.length > 0)
const ariaLabel = computed(() =>
  props.loading && !hasDays.value
    ? `Status history of ${props.name}: loading`
    : stripAriaLabel(props.name, props.days),
)
</script>

<template>
  <div class="status-strip-wrap">
    <div
      class="status-strip"
      role="img"
      :aria-label="ariaLabel"
      :aria-busy="loading && !hasDays ? 'true' : undefined"
    >
      <template v-if="hasDays">
        <span
          v-for="(day, index) in days"
          :key="day.date || `empty-${index}`"
          class="status-strip-day"
          :title="dayAriaLabel(day, '')"
        >
          <span class="status-strip-track">
            <span
              v-for="segment in daySegments(day)"
              :key="`${segment.status}-${segment.approximate ? 'approx' : 'tracked'}`"
              class="status-strip-seg"
              :class="[
                statusHistoryClass(segment.status),
                { 'is-approx': segment.approximate },
              ]"
              :style="{ height: `${segment.percent}%` }"
            />
          </span>
        </span>
      </template>
      <span
        v-else
        class="status-strip-placeholder"
        :class="{ 'is-loading': loading }"
        aria-hidden="true"
      />
    </div>
  </div>
</template>

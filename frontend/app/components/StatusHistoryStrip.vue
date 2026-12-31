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

const ariaLabel = computed(() => stripAriaLabel(props.name, props.days))
</script>

<template>
  <div class="status-strip-wrap">
    <div
      class="status-strip"
      role="img"
      :aria-label="ariaLabel"
      :aria-busy="loading ? 'true' : undefined"
    >
      <template v-if="loading">
        <span
          v-for="index in 60"
          :key="`skeleton-${index}`"
          class="status-strip-day status-strip-skeleton animate-pulse motion-reduce:animate-none"
        />
      </template>
      <template v-else>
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
    </div>
  </div>
</template>

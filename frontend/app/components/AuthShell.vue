<script setup lang="ts">
// The column every credentials screen sits in, as in the reviewed preview: a
// centred heading, one card under it, and an optional line of small print
// beneath. The page itself already carries the navbar and the footer.
withDefaults(
  defineProps<{ title: string; lead?: string; icon?: string; footnoteRelaxed?: boolean }>(),
  {
    lead: '',
    icon: '',
    footnoteRelaxed: false,
  },
)
</script>

<template>
  <div
    class="mx-auto flex w-full max-w-7xl justify-center px-4 pb-16 pt-8 sm:px-6 sm:pt-10 lg:px-8"
  >
    <div class="w-full max-w-[27rem] text-center">
      <span
        v-if="icon"
        class="mx-auto grid size-14 place-items-center rounded-2xl bg-primary/10 text-primary"
      >
        <AppIcon :name="icon" class="size-7" />
      </span>

      <h1
        class="text-[1.9rem] font-bold tracking-[-0.035em] sm:text-[2.1rem]"
        :class="icon ? 'mt-5' : ''"
      >
        {{ title }}
      </h1>

      <p
        v-if="lead"
        class="mx-auto mt-2 max-w-sm text-sm leading-relaxed text-base-content/50"
      >
        {{ lead }}
      </p>

      <slot />

      <p
        v-if="$slots.footnote"
        class="mt-5 text-center text-[11px] text-base-content/40"
        :class="footnoteRelaxed ? 'leading-relaxed' : ''"
      >
        <slot name="footnote" />
      </p>
    </div>
  </div>
</template>

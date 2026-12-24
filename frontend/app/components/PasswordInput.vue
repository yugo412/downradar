<script setup lang="ts">
// A password field with a way to look at what was typed. A password typed twice
// by mistake is the usual reason a sign in fails, and the reset and register
// screens have no confirmation field to catch it, so being able to read it back
// matters more there than anywhere.
defineOptions({ inheritAttrs: false })

const model = defineModel<string>({ required: true })

// The label above the field names what is being typed, and the switch inside it
// says what it is showing: a password is the usual secret here, and another kind
// of one can name itself rather than being called a password.
defineProps<{ label: string; secret?: string; invalid?: boolean }>()

const id = useId()
const shown = ref(false)
</script>

<template>
  <div>
    <label :for="id" class="block text-xs font-semibold text-base-content/65">
      {{ label }}
      <span class="relative mt-1.5 block">
        <input
          :id="id"
          v-model="model"
          :type="shown ? 'text' : 'password'"
          class="input h-10 w-full pr-10 text-sm"
          :class="{ 'input-error': invalid }"
          :aria-invalid="invalid || undefined"
          v-bind="$attrs"
        />
        <button
          type="button"
          class="absolute right-2 top-1/2 grid size-7 -translate-y-1/2 place-items-center rounded-md text-base-content/35 hover:bg-base-200 hover:text-base-content"
          :aria-label="shown ? `Hide ${secret ?? 'password'}` : `Show ${secret ?? 'password'}`"
          :aria-pressed="shown"
          @click="shown = !shown"
        >
          <AppIcon :name="shown ? 'eye-off' : 'eye'" class="size-4" />
        </button>
      </span>
      <slot />
    </label>
  </div>
</template>

<script setup lang="ts">
import type { AuthProvider } from '~/types/api'

// The provider buttons and the rule under them, shown only for the providers
// this deployment actually configured. A site without any opens on the form
// alone rather than on a button that would fail.
const props = withDefaults(defineProps<{ providers: AuthProvider[]; next?: string }>(), {
  next: '',
})

const { signInURL } = useAuthProviders()
</script>

<template>
  <div v-if="props.providers.length">
    <div class="space-y-2.5">
      <a
        v-for="p in props.providers"
        :key="p.name"
        :href="signInURL(p.name, props.next)"
        class="btn btn-outline h-10 w-full justify-center gap-2 border-base-300 bg-base-100 text-sm font-semibold"
      >
        <ProviderIcon :name="p.name" class="size-4" />
        Continue with {{ p.label }}
      </a>
    </div>

    <div
      class="my-5 flex items-center gap-3 text-[10px] font-bold uppercase tracking-[0.14em] text-base-content/30"
    >
      <span class="h-px flex-1 bg-base-300" />OR<span class="h-px flex-1 bg-base-300" />
    </div>
  </div>
</template>

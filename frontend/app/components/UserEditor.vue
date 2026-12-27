<script setup lang="ts">
import type { AdminUser, Role } from '~/types/api'

const props = defineProps<{ user: AdminUser }>()

const emit = defineEmits<{
  close: []
  saved: []
}>()

const name = ref(props.user.name)
const email = ref(props.user.email)
const role = ref<Role>(props.user.role)
const busy = ref(false)
const error = ref('')

const roles: { value: Role; label: string }[] = [
  { value: 'admin', label: 'admin: everything, including people' },
  { value: 'moderator', label: 'moderator: the service catalogue' },
  { value: 'subscriber', label: 'subscriber: services of their own' },
]

async function save() {
  busy.value = true
  error.value = ''

  try {
    await $fetch(`/api/v1/users/${props.user.id}`, {
      method: 'PATCH',
      body: { name: name.value, email: email.value, role: role.value },
    })
    emit('saved')
  } catch (err) {
    error.value = apiError(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AppModal :open="true" labelled-by="user-editor-title" size="md" @close="emit('close')">
    <div class="modal-header pb-2">
      <div class="min-w-0">
        <h2 id="user-editor-title" class="text-base font-bold tracking-tight">
          Edit {{ user.name }}
        </h2>
        <p class="mt-0.5 text-xs text-base-content/45">Name, sign in address and role.</p>
      </div>
      <button
        type="button"
        class="btn btn-text btn-xs btn-circle h-7 w-7 shrink-0 text-base-content/40"
        aria-label="Close dialog"
        @click="emit('close')"
      >
        <AppIcon name="x" class="size-4" />
      </button>
    </div>

    <form class="modal-body space-y-4 py-3" @submit.prevent="save">
      <label class="block text-xs font-semibold text-base-content/65">
        Name
        <input
          v-model="name"
          type="text"
          class="input mt-1.5 h-10 w-full text-sm"
          maxlength="80"
          required
        />
      </label>

      <label class="block text-xs font-semibold text-base-content/65">
        Email
        <input
          v-model="email"
          type="email"
          class="input mt-1.5 h-10 w-full text-sm"
          required
        />
        <span class="mt-1 block text-[11px] leading-relaxed font-normal text-base-content/45">
          This is the address they sign in with, so changing it changes their login.
        </span>
      </label>

      <label class="block text-xs font-semibold text-base-content/65">
        Role
        <select v-model="role" class="select mt-1.5 h-10 w-full text-sm">
          <option v-for="r in roles" :key="r.value" :value="r.value">{{ r.label }}</option>
        </select>
      </label>

      <p v-if="error" role="alert" class="field-error">{{ error }}</p>

      <div class="flex flex-wrap items-center justify-end gap-2 pt-1">
        <button
          type="button"
          class="btn btn-outline btn-sm h-9 border-base-300 bg-base-100"
          :disabled="busy"
          @click="emit('close')"
        >
          Cancel
        </button>
        <button type="submit" class="btn btn-primary btn-sm h-9 gap-1.5" :disabled="busy">
          <span v-if="busy" class="loading loading-spinner loading-xs" />
          <AppIcon v-else name="check" class="size-3.5" />
          Save changes
        </button>
      </div>
    </form>
  </AppModal>
</template>

<script setup lang="ts">
const { theme, toggleTheme } = useTheme()

const label = computed(() =>
  theme.value === 'dark' ? 'Switch to light mode' : 'Switch to dark mode',
)
</script>

<template>
  <div class="nav-icon-btn nav-theme" :title="label">
    <label class="swap swap-rotate">
      <input
        type="checkbox"
        value="dark"
        class="theme-controller"
        :checked="theme === 'dark'"
        :aria-label="label"
        @click.prevent="toggleTheme"
      />
      <span class="swap-off icon-[tabler--sun]"></span>
      <span class="swap-on icon-[tabler--moon]"></span>
    </label>
  </div>
</template>

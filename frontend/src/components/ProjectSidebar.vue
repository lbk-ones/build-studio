<script setup lang="ts">
defineProps<{
  label: string
  countLabel: string
  projects: { id: string; name: string; count: number }[]
  selected: string
}>()
const emit = defineEmits<{ select: [id: string] }>()
</script>

<template>
  <nav class="card project-sidebar" :aria-label="label">
    <button v-for="project in projects" :key="project.id" type="button"
      :class="{ selected: selected === project.id }" :aria-pressed="selected === project.id"
      :title="project.name" @click="emit('select', project.id)">
      <span class="truncate">{{ project.name }}</span>
      <span class="project-count" :aria-label="`${countLabel} ${project.count}`">{{ project.count }}</span>
    </button>
  </nav>
</template>

<style scoped>
.project-sidebar { display: grid; gap: 3px; padding: 6px; }
.project-sidebar button {
  display: flex; align-items: center; justify-content: space-between; gap: 8px;
  min-width: 0; padding: 8px 10px; border: 0; border-radius: 6px; background: transparent;
  color: var(--text); font: inherit; text-align: start; cursor: pointer;
}
.project-sidebar button:hover, .project-sidebar button.selected { background: #efebff; color: var(--accent); }
.project-sidebar button.selected { font-weight: 650; }
.project-count { flex: 0 0 auto; color: var(--muted); font-size: 11px; font-variant-numeric: tabular-nums; }
</style>

<script setup lang="ts">
const directory = defineModel<string>()
</script>

<template>
  <el-select v-model="directory" filterable allow-create default-first-option clearable
    aria-label="步骤工作目录" placeholder="工作目录 · 沿用"
    title="留空沿用。输入相对于项目工作目录的子目录，或选择当前项目的工作目录。">
    <el-option value="." label="当前项目的工作目录" />
  </el-select>
</template>

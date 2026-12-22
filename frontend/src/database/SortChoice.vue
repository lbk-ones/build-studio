<script setup lang="ts">
import Modal from '../components/Modal.vue'

defineProps<{ names: string[], local?: boolean }>()
defineEmits<{ apply: [only: boolean], cancel: [] }>()
</script>

<template>
  <Modal :title="local ? '是否只显示排序字段？' : '是否只查询排序字段？'" @close="$emit('cancel')">
    <div class="sort-fields"><span v-for="(name, i) in names" :key="i">{{ name }}</span></div>
    <p>{{ local ? '仅在当前页排序和调整可见列，不会重新执行脚本。' : '两种方式都会按所选字段排序。只查询排序字段时，结果将以只读方式显示。' }}</p>
    <template #footer>
      <el-button @click="$emit('cancel')">取消</el-button>
      <el-button @click="$emit('apply', false)">{{ local ? '显示全部字段' : '查询全部字段' }}</el-button>
      <el-button type="primary" @click="$emit('apply', true)">{{ local ? '只显示排序字段' : '只查询排序字段' }}</el-button>
    </template>
  </Modal>
</template>

<style scoped>
.sort-fields { display: flex; flex-wrap: wrap; gap: 6px; max-height: 32vh; overflow: auto; }
.sort-fields span { padding: 5px 8px; color: #5441b6; background: #f0eeff; border-radius: 5px; font: 13px Consolas, monospace; overflow-wrap: anywhere; }
p { margin-bottom: 0; font-size: 13px; color: #626b86; line-height: 1.7; }
</style>

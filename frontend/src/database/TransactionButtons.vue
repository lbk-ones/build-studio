<script setup lang="ts">
import { CheckCheck, GitBranch, Undo2 } from 'lucide-vue-next'

defineProps<{ active: boolean, disabled: boolean, independent: boolean }>()
defineEmits<{ begin: [], confirm: [action: 'commit' | 'rollback'] }>()
</script>

<template>
  <div class="transaction-buttons" role="group" aria-label="事务">
    <button v-if="!active" type="button" class="db-btn" :disabled="disabled"
      :title="independent ? '仅为此脚本的独立连接开启事务' : '共享连接关闭自动提交，普通查询和表浏览加入该事务'" @click="$emit('begin')">
      <GitBranch :size="14" />开启事务
    </button>
    <template v-else>
      <button type="button" class="db-btn commit" :disabled="disabled" title="提交当前连接中的全部修改" @click="$emit('confirm', 'commit')">
        <CheckCheck :size="14" />提交
      </button>
      <button type="button" class="db-btn rollback" :disabled="disabled" title="回滚当前连接中的全部修改" @click="$emit('confirm', 'rollback')">
        <Undo2 :size="14" />回滚
      </button>
    </template>
  </div>
</template>

<style scoped>
.transaction-buttons { display: flex; gap: 2px; }
.transaction-buttons .commit { color: #0b7651; }
.transaction-buttons .rollback { color: #aa6512; }
@container (max-width: 800px) {
  .transaction-buttons .db-btn { padding-inline: 3px; }
}
</style>

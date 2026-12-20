<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'
import { Send } from 'lucide-vue-next'
import { batchInput, canSendCommands, type BatchTarget } from '../agentShell'
import { errorText } from '../studio'
import { useTerminalWorkspace } from '../terminalWorkspace'
import Modal from './Modal.vue'

const emit = defineEmits<{ close: [] }>()
const workspace = useTerminalWorkspace()
const available = computed(() => workspace.agentTabs.filter(canSendCommands))
const checked = ref(new Set(available.value.filter(tab => tab.active).map(tab => tab.id)))
const selected = computed(() => available.value.filter(tab => checked.value.has(tab.id)))
const text = ref('')
const commands = computed(() => batchInput(text.value))
const preview = shallowRef<BatchTarget[]>()
const changed = computed(() => preview.value?.some(tab =>
  !available.value.some(current => current.id === tab.id && current.sendInput === tab.sendInput)))
const sending = ref(false)
const results = ref(new Map<string, string>())
const submitted = computed(() => sending.value || results.value.size > 0)
const title = computed(() => sending.value ? '正在发送命令' : submitted.value ? '发送结果'
  : preview.value ? '确认批量发送' : '批量发送命令')

async function send() {
  const targets = preview.value
  const { input } = commands.value
  if (!input || !targets?.length || changed.value || submitted.value) return
  sending.value = true
  await Promise.all(targets.map(async tab => {
    try {
      await tab.sendInput(input)
      results.value.set(tab.id, '')
    } catch (error) {
      results.value.set(tab.id, errorText(error) || '发送失败')
    }
  }))
  sending.value = false
}
</script>

<template>
  <Modal :title="title" :busy="sending" wide @close="emit('close')">
    <div class="batch-form">
      <div class="list-toolbar">
        <strong>目标终端（{{ preview?.length ?? selected.length }}）</strong>
        <el-checkbox v-if="!preview" :model-value="!!available.length && selected.length === available.length"
          :indeterminate="!!selected.length && selected.length < available.length" :disabled="!available.length"
          @change="value => checked = new Set(value ? available.map(tab => tab.id) : [])">全选已连接终端</el-checkbox>
      </div>
      <div class="targets" aria-live="polite">
        <p v-if="!preview && !available.length" class="muted">暂无已连接的 Agent 原生终端。</p>
        <div v-for="tab in preview ?? available" :key="tab.id" class="target">
          <el-checkbox v-if="!preview" :model-value="checked.has(tab.id)" :aria-label="'选择 ' + tab.name"
            @change="value => value ? checked.add(tab.id) : checked.delete(tab.id)" />
          <div>
            <strong>{{ tab.name }}</strong>
            <small>{{ [tab.target, tab.platform].filter(Boolean).join(' · ') }}</small>
          </div>
          <span v-if="submitted" class="result" :class="{ failed: results.get(tab.id) }">
            {{ results.has(tab.id) ? results.get(tab.id) || '已发送' : '发送中…' }}
          </span>
        </div>
      </div>
      <template v-if="!submitted">
        <strong>命令{{ commands.lines ? '（' + commands.lines + ' 行）' : '' }}</strong>
        <pre v-if="preview">{{ text }}</pre>
        <el-input v-else v-model="text" type="textarea" class="script-input" :rows="5" spellcheck="false"
          aria-label="批量命令" placeholder="每行一条命令，发送时自动按回车" />
        <p v-if="changed" class="failed" role="alert">目标终端已断开或发生变化，请返回重新选择。</p>
        <p v-else-if="text && commands.error" class="failed" role="alert">{{ commands.error }}</p>
        <p v-else class="muted">每行末尾自动发送回车，不等待上一条命令结束。请确认所有目标都在命令提示符下，且没有未提交的输入。</p>
      </template>
      <p v-else class="muted">“已发送”仅表示输入已写入终端。请打开各终端查看实际执行结果。</p>
    </div>
    <template #footer>
      <div class="row-actions dialog-footer-actions">
        <el-button v-if="submitted" type="primary" :loading="sending" @click="emit('close')">完成</el-button>
        <template v-else-if="preview">
          <el-button @click="preview = undefined">返回修改</el-button>
          <el-button type="primary" :disabled="changed" @click="send"><Send :size="14" />确认发送到 {{ preview.length }} 个终端</el-button>
        </template>
        <template v-else>
          <el-button @click="emit('close')">取消</el-button>
          <el-button type="primary" :disabled="!selected.length || !commands.input" @click="preview = selected">预览命令与目标</el-button>
        </template>
      </div>
    </template>
  </Modal>
</template>

<style scoped lang="scss">
.batch-form { display: grid; gap: 10px; line-height: 1.6; overflow-wrap: anywhere; }
.targets { max-height: 27vh; overflow: auto; border: 1px solid var(--line); border-radius: 9px; }
.target, .targets p { display: flex; align-items: center; gap: 12px; padding: 9px 13px; font-size: 13px; }
.target + .target { border-top: 1px solid var(--line); }
small { display: block; font-size: 12px; }
.result { margin-left: auto; max-width: 50%; color: #137453; }
.failed { color: #ba374f; }
pre { margin: 0; padding: 12px; max-height: 26vh; overflow: auto; white-space: pre-wrap; border-radius: 9px; background: #171b2d; color: #e0e5f4; font-size: 13px; }
p { font-size: 13px; }
</style>

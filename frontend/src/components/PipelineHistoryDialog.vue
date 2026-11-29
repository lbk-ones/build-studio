<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import Modal from './Modal.vue'
import { api, errorText, pairText, useStudio, type Pipeline } from '../studio'

const props = defineProps<{ pipeline: Pipeline }>()
const emit = defineEmits<{ close: []; restored: [] }>()
const store = useStudio()
const history = ref<Pipeline[]>([])
const chosen = ref<number>()
const busy = ref(false)
const confirm = ref(false)
const problem = ref('')
const selected = computed(() => history.value.find(item => item.version === chosen.value))

async function load() {
  busy.value = true
  problem.value = ''
  confirm.value = false
  try {
    history.value = await api.PipelineHistory(props.pipeline.id) ?? []
    chosen.value = history.value[0]?.version
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}

async function restore() {
  if (!selected.value || !history.value.length || busy.value) return
  busy.value = true
  problem.value = ''
  try {
    const saved = await api.RestorePipelineVersion(props.pipeline.id, selected.value.version, history.value[0].version)
    store.tell('已恢复为新版本 v' + saved.version)
    emit('restored')
  } catch (reason) {
    problem.value = errorText(reason)
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <Modal :title="'版本历史 · ' + pipeline.name" wide :busy="busy" @close="emit('close')">
    <div class="form-stack">
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}<el-button text type="primary" @click="load">刷新版本</el-button></div>
      <p v-if="!history.length && !problem" class="muted">{{ busy ? '正在加载版本…' : '暂无历史版本' }}</p>
      <el-select v-if="history.length" v-model="chosen" aria-label="查看版本" :disabled="busy" @change="confirm = false">
        <el-option v-for="(item, index) in history" :key="item.version" :value="item.version"
          :label="`v${item.version}${index === 0 ? ' · 当前' : ''} · ${item.name}`" />
      </el-select>
      <div v-if="selected" class="form-stack">
        <p v-if="selected.description" class="muted">{{ selected.description }}</p>
        <section v-if="Object.keys(selected.params ?? {}).length">
          <strong>默认参数</strong>
          <pre class="history-config">{{ pairText(selected.params, selected.paramComments) }}</pre>
          <small v-if="selected.requiredParams?.length">必填 {{ selected.requiredParams.join('、') }}</small>
        </section>
        <section class="history-stages" aria-label="阶段与步骤">
          <div v-for="(stage, index) in selected.stages" :key="index">
            <strong>{{ stage.name }}</strong>
            <span>{{ (stage.steps ?? []).map(step => step.name).join(' · ') }}</span>
          </div>
        </section>
        <details>
          <summary>完整配置</summary>
          <pre class="history-config">{{ JSON.stringify(selected, null, 2) }}</pre>
        </details>
      </div>
      <p v-if="confirm">将 v{{ chosen }} 的配置保存为一个新版本？</p>
    </div>
    <template #footer>
      <div class="dialog-actions">
        <el-button :disabled="busy" @click="confirm ? confirm = false : emit('close')">{{ confirm ? '取消回滚' : '关闭' }}</el-button>
        <el-button v-if="selected && selected.version !== history[0]?.version" :disabled="busy" :loading="busy"
          type="primary" @click="confirm ? restore() : confirm = true">{{ confirm ? '确认回滚' : '回滚到此版本' }}</el-button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.history-config { margin-block: 5px; max-height: 42dvh; overflow: auto; padding: 10px 12px; border-radius: 7px; background: var(--canvas); font-size: 12px; }
.history-stages { display: grid; gap: 4px; }
.history-stages > div { display: grid; gap: 3px; padding: 7px 10px; border: 1px solid var(--line); border-radius: 6px; }
.history-stages span { color: var(--muted); font-size: 12px; }
</style>

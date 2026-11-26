<script setup lang="ts">
import { ref, watch } from 'vue'
import { Box, Copy, ExternalLink, FolderOpen, Package, TerminalSquare, Trash2 } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import { api, copyText, errorText, formatBytes, formatTime, useStudio, type Artifact, type Component } from '../studio'

const props = defineProps<{ section: 'components' | 'artifacts' | 'settings' }>()
const store = useStudio()
const components = ref<Component[]>([])
const artifacts = ref<Artifact[]>([])
const problem = ref('')
const scriptCommands: Partial<Record<string, { inline: string; file: string }>> = {
  'js-script': { inline: 'node - [参数…]', file: 'node "<脚本绝对路径>" [参数…]' },
  'python-script': { inline: 'python -u - [参数…]', file: 'python -u "<脚本绝对路径>" [参数…]' },
  'shell-script': { inline: 'bash -s -- [参数…]', file: 'bash "<脚本绝对路径>" [参数…]' },
}
const removal = ref<Artifact | 'all'>()
const deleting = ref(false)
const removalError = ref('')

async function load() {
  problem.value = ''
  try {
    if (props.section === 'components') components.value = await api.Components() ?? []
    if (props.section === 'artifacts') artifacts.value = await api.Artifacts() ?? []
  } catch (reason) {
    problem.value = errorText(reason)
  }
}
watch(() => props.section, load, { immediate: true })
watch(() => store.revision, () => { if (props.section === 'artifacts') void load() })

async function action(task: () => Promise<unknown>, success = '') {
  try {
    await task()
    if (success) store.tell(success)
  } catch (reason) {
    problem.value = errorText(reason)
  }
}

function askRemoval(id: string) {
  removalError.value = ''
  removal.value = id === 'all' ? 'all' : artifacts.value.find(item => item.id === id)
}

async function removeArtifacts() {
  const target = removal.value
  if (deleting.value || !target) return
  deleting.value = true
  removalError.value = ''
  try {
    if (target === 'all') {
      const count = await api.DeleteAllArtifacts()
      store.tell(`已删除 ${count} 项制品`)
    } else {
      await api.DeleteArtifact(target.id)
      store.tell('已删除制品')
    }
    removal.value = undefined
  } catch (reason) {
    removalError.value = errorText(reason)
  } finally {
    await load()
    deleting.value = false
  }
}
</script>

<template>
  <div class="page">
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <template v-if="section === 'components'">
      <header class="page-heading"><div><h1>组件库</h1><p>在流水线中组合命令、脚本、归档、上传、部署和通知步骤。</p></div></header>
      <section class="library-grid"><article v-for="item in components" :key="item.id" class="card library-card">
        <div class="library-card-top"><span class="icon-tile purple"><TerminalSquare v-if="item.id === 'process'" :size="20" /><Box v-else :size="20" /></span><el-tag size="small">v{{ item.version }}</el-tag></div>
        <h3>{{ item.name }}</h3><p>{{ item.description }}</p><div class="stage-chips"><el-tag size="small">{{ item.category }}</el-tag></div>
        <details v-if="scriptCommands[item.id]" class="component-command-details">
          <summary>命令示例</summary>
          <dl class="component-commands">
            <dt>内联脚本</dt><dd><code>{{ scriptCommands[item.id]?.inline }}</code></dd>
            <dt>项目文件</dt><dd><code>{{ scriptCommands[item.id]?.file }}</code></dd>
          </dl>
          <p>内联代码通过标准输入传入，文件模式使用绝对路径。方括号内为可选参数。</p>
        </details>
      </article></section>
    </template>
    <template v-else-if="section === 'artifacts'">
      <header class="page-heading"><div><h1>制品管理</h1><p>查看带 SHA-256 校验值的本地归档文件。</p></div><el-button type="danger" plain :disabled="!artifacts.length" @click="askRemoval('all')"><Trash2 :size="16" />删除全部</el-button></header>
      <section class="card">
        <div v-if="!artifacts.length" class="empty-state"><span class="empty-icon"><Package :size="24" /></span><strong>暂无制品</strong><p>运行包含归档步骤的流水线以收集构建输出。</p><RouterLink to="/pipelines" class="button">查看流水线</RouterLink></div>
        <el-table v-else :data="artifacts" row-key="id" class="studio-table">
          <el-table-column label="制品名称" min-width="180" show-overflow-tooltip><template #default="{ row: item }"><strong :title="item.path">{{ item.name }}</strong></template></el-table-column>
          <el-table-column label="所属项目" min-width="128"><template #default="{ row: item }"><RouterLink class="text-link" :to="'/executions/' + item.executionId">{{ item.projectName }}</RouterLink></template></el-table-column>
          <el-table-column label="大小" width="100"><template #default="{ row: item }">{{ formatBytes(item.size) }}</template></el-table-column>
          <el-table-column label="归档时间" width="132"><template #default="{ row: item }">{{ formatTime(item.createdAt) }}</template></el-table-column>
          <el-table-column label="操作" width="145">
            <template #default="{ row: item }"><div class="row-actions">
              <el-button class="icon-button" text title="复制 SHA-256" aria-label="复制 SHA-256" @click="action(() => copyText(item.sha256), '已复制 SHA-256')"><Copy :size="16" /></el-button>
              <el-button class="icon-button" text title="打开制品目录" aria-label="打开制品目录" @click="action(() => api.OpenArtifactFolder(item.id))"><FolderOpen :size="17" /></el-button>
              <el-button class="icon-button" type="danger" text title="删除制品" aria-label="删除制品" @click="askRemoval(item.id)"><Trash2 :size="16" /></el-button>
            </div></template>
          </el-table-column>
        </el-table>
      </section>
    </template>
    <template v-else>
      <header class="page-heading"><div><h1>设置</h1><p>查看应用版本和本地数据目录。</p></div></header>
      <section class="card settings-card">
        <div class="card-heading"><div><h2>本地数据</h2><p>保存项目配置、执行记录、日志和制品。</p></div></div>
        <div class="settings-row"><div><strong>数据目录</strong><code>{{ store.info?.dataDir ?? '—' }}</code></div><el-button @click="action(() => api.OpenDataFolder())"><ExternalLink :size="15" />打开目录</el-button></div>
        <div class="settings-row"><strong>应用版本</strong><span>Build Studio {{ store.info?.version }}</span></div>
        <div class="settings-row"><strong>构建并发</strong><span>全局 2 · 每个工作目录 1</span></div>
        <div class="settings-row"><strong>单次构建超时</strong><span>60 分钟</span></div>
      </section>
    </template>
  </div>
  <Modal v-if="removal" :title="removal === 'all' ? '删除全部制品' : '删除制品'" :busy="deleting" @close="removal = undefined">
    <p>{{ removal === 'all' ? '将永久删除全部本地归档文件。' : `将永久删除归档文件「${removal.name}」。` }}历史执行记录会保留。</p>
    <p v-if="removalError" class="inline-error" role="alert">{{ removalError }}</p>
    <template #footer><div class="row-actions dialog-footer-actions"><el-button :disabled="deleting" @click="removal = undefined">取消</el-button><el-button type="danger" :loading="deleting" @click="removeArtifacts">{{ removal === 'all' ? '删除全部' : '删除' }}</el-button></div></template>
  </Modal>
</template>

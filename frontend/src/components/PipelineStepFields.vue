<script setup lang="ts">
import { computed } from 'vue'
import DeliveryFields from './DeliveryFields.vue'
import RepositoryFields from './RepositoryFields.vue'
import ReferenceInput from './ReferenceInput.vue'
import { requiredField, scriptTools, type Credential, type Tool, type ToolVersion } from '../studio'
import type { StepDraft } from '../pipelineSteps'

const props = defineProps<{
  step: StepDraft
  path: string
  tools: Tool[]
  localBuild: boolean
  localToolNames: ReadonlySet<string>
  agentToolNames?: ReadonlySet<string> | null
  credentials: Credential[]
  toolsLoading: boolean
  toolsProblem: string
  post?: boolean
}>()
const emit = defineEmits<{ 'tool-menu-open': [] }>()

const step = props.step
const showToolStatus = computed(() => props.localBuild || props.agentToolNames !== undefined)
const toolsByName = computed(() => new Map(props.tools.map(tool => [tool.name, tool])))
const selectedTool = computed(() =>
  step.selectedTool ?? (step.toolVersion || toolsByName.value.has(step.command) ? step.command : ''))
const toolOptions = computed(() => {
  const options = props.tools.map(tool => ({
    name: tool.name,
    label: tool.label === tool.name ? tool.label : `${tool.label} · ${tool.name}`,
  }))
  if (selectedTool.value && !toolsByName.value.has(selectedTool.value)) {
    options.unshift({ name: selectedTool.value, label: selectedTool.value })
  }
  return options
})

function selectTool(name: string) {
  step.selectedTool = name
  step.toolVersion = ''
  if (name) step.command = name
}

const versions = computed(() => toolsByName.value.get(
  step.component === 'git-vcs' ? 'git' : step.component === 'act' ? 'act' : scriptTools[step.component] ?? selectedTool.value,
)?.versions ?? [])

function versionLabel(entry: ToolVersion) {
  if (!entry.available) return entry.version + ' · 路径不可用'
  return entry.path ? entry.version : entry.version + ' · Agent'
}

function updateStepSetting(key: string, value: string) {
  step.settings = { ...step.settings, [key]: value }
}
</script>

<template>
  <template v-if="step.component === 'process' || scriptTools[step.component]">
    <div :class="{ 'form-grid': scriptTools[step.component] || selectedTool }">
      <el-form-item v-if="scriptTools[step.component]" label="脚本来源">
        <el-select :model-value="step.settings?.source || 'inline'" aria-label="脚本来源" @update:model-value="updateStepSetting('source', $event)">
          <el-option value="inline" label="内联脚本" />
          <el-option value="file" label="项目文件" />
        </el-select>
      </el-form-item>
      <el-form-item v-else label="工具链">
        <el-select :model-value="selectedTool" aria-label="工具链" filterable :loading="toolsLoading"
          @visible-change="open => { if (open) emit('tool-menu-open') }" @update:model-value="selectTool($event)">
          <el-option value="" label="自定义命令" />
          <el-option v-for="tool in toolOptions" :key="tool.name" :value="tool.name" :label="tool.label"
            :class="{ 'tool-option-with-status': showToolStatus }">
            <span>{{ tool.label }}</span>
            <div v-if="showToolStatus" class="tool-option-status">
              <el-tag :type="localToolNames.has(tool.name) ? 'success' : 'danger'" size="small" effect="dark">
                本机{{ localToolNames.has(tool.name) ? '可用' : '未检测到' }}
              </el-tag>
              <el-tag v-if="agentToolNames === null" type="info" size="small" effect="dark">Agent 状态未知</el-tag>
              <el-tag v-else-if="agentToolNames" :type="agentToolNames.has(tool.name) ? 'success' : 'danger'" size="small" effect="dark">
                Agent {{ agentToolNames.has(tool.name) ? '可用' : '未检测到' }}
              </el-tag>
            </div>
          </el-option>
        </el-select>
      </el-form-item>
      <el-form-item v-if="scriptTools[step.component] || selectedTool" :label="step.component === 'taskfile' || !scriptTools[step.component] ? '工具版本' : '解释器版本'">
        <el-select :model-value="step.toolVersion || ''" aria-label="工具版本" @update:model-value="step.toolVersion = $event">
          <el-option value="" label="跟随项目或全局默认" />
          <el-option v-if="step.toolVersion && !versions.some(entry => entry.version === step.toolVersion)" :value="step.toolVersion" :label="step.toolVersion + ' · 未配置'" disabled />
          <el-option v-for="entry in versions" :key="entry.version" :value="entry.version" :label="versionLabel(entry)" :disabled="!entry.available" />
        </el-select>
        <small v-if="!toolsLoading && !toolsProblem && !step.toolVersion && !versions.some(entry => entry.available)">可在工具链中安装或登记版本。</small>
      </el-form-item>
    </div>
    <template v-if="scriptTools[step.component]">
      <el-form-item v-if="step.settings?.source === 'file'" label="脚本文件" :prop="`${path}.settings.file`" :rules="requiredField('脚本文件路径')">
        <ReferenceInput :model-value="step.settings?.file" placeholder="相对于项目工作目录" @update:model-value="updateStepSetting('file', $event)" />
      </el-form-item>
      <el-form-item v-else :label="step.component === 'taskfile' ? 'Taskfile 内容' : '脚本内容'" :prop="`${path}.settings.script`" :rules="requiredField('脚本内容')">
        <ReferenceInput :model-value="step.settings?.script" class="script-input" type="textarea" :autosize="{ minRows: 6, maxRows: 12 }" resize="none" spellcheck="false" @update:model-value="updateStepSetting('script', $event)" />
        <small>支持在预览时展开 <code>${params.name}</code>、<code>${vars.name}</code> 等引用。</small>
      </el-form-item>
    </template>
    <el-form-item v-else-if="!selectedTool" label="可执行程序" :prop="`${path}.command`" :rules="requiredField('可执行程序')">
      <ReferenceInput :model-value="step.command" placeholder="命令名称、绝对路径或变量" @update:model-value="step.command = $event; step.selectedTool = ''" />
    </el-form-item>
    <el-form-item label="参数">
      <ReferenceInput v-model="step.argsText" type="textarea" :autosize="{ minRows: 5, maxRows: 12 }" resize="none" placeholder="每行一个参数" />
      <small v-if="step.component === 'taskfile'">每行填写一个任务名或 Task 参数，留空运行 default。</small>
      <small v-else>支持以 # 开头的整行注释。</small>
    </el-form-item>
  </template>
  <template v-else-if="step.component === 'archive'">
    <el-form-item label="制品操作">
      <el-select :model-value="step.settings?.operation || 'archive'" aria-label="制品操作"
        @update:model-value="updateStepSetting('operation', $event)">
        <el-option label="归档制品" value="archive" />
        <el-option label="删除制品" value="delete" />
      </el-select>
    </el-form-item>
    <el-form-item v-if="step.settings?.operation === 'delete'" label="目标执行 ID">
      <ReferenceInput :model-value="step.settings?.executionId" placeholder="留空使用本次或来源执行"
        @update:model-value="updateStepSetting('executionId', $event)" />
      <small>关联工作流留空时使用来源构建。也可填同一项目的历史执行 ID。</small>
    </el-form-item>
    <el-form-item :label="step.settings?.operation === 'delete' ? '删除匹配规则' : '归档匹配规则'"
      :prop="`${path}.pattern`" :rules="requiredField('制品匹配规则')">
      <ReferenceInput v-model="step.pattern" type="textarea" :autosize="{ minRows: 4, maxRows: 12 }" resize="none" spellcheck="false"
        :placeholder="step.settings?.operation === 'delete' ? '例如 dist/**/*.zip' : 'dist\ndeploy.sh\nconfig/*.yml'" />
      <small v-if="step.settings?.operation === 'delete'">按归档前的相对路径匹配。每行一个文件、目录或 Glob，匹配的制品及其记录会一起删除。</small>
      <small v-else>每行填写一个相对于项目工作目录的文件、目录或 Glob。目录会递归归档，重复匹配的文件只收录一次。</small>
    </el-form-item>
  </template>
  <template v-else-if="step.component === 'git-vcs' || step.component === 'act'">
    <RepositoryFields :step="step" :credentials="credentials" />
    <el-form-item v-if="step.component === 'git-vcs' || step.settings?.mode !== 'remote'" label="工具版本">
      <el-select v-model="step.toolVersion" clearable placeholder="跟随项目或全局默认">
        <el-option v-if="step.toolVersion && !versions.some(entry => entry.version === step.toolVersion)"
          :value="step.toolVersion" :label="step.toolVersion + ' · 未配置'" disabled />
        <el-option v-for="entry in versions" :key="entry.version" :value="entry.version"
          :label="versionLabel(entry)" :disabled="!entry.available" />
      </el-select>
    </el-form-item>
  </template>

  <DeliveryFields v-else :step="step" :credentials="credentials" />
  <div class="editor-row editor-options">
    <el-form-item label="超时秒数"><el-input-number v-model="step.timeout" :min="0" :max="3600" :precision="0" :value-on-clear="0" /></el-form-item>
    <el-form-item v-if="!post"><el-checkbox v-model="step.always">前序失败后仍执行</el-checkbox></el-form-item>
  </div>
</template>

<style scoped>
.tool-option-with-status.ep-select-dropdown__item { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 4px 12px; height: auto; line-height: 1.5; padding-block: 7px; white-space: normal; }
.tool-option-status { display: flex; flex-wrap: wrap; gap: 4px; }
</style>

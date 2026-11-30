<script setup lang="ts">
import { computed } from 'vue'
import ReferenceInput from './ReferenceInput.vue'
import type { Credential, Step } from '../studio'

const props = defineProps<{ step: Pick<Step, 'component' | 'settings' | 'credentialId'>; credentials: Credential[] }>()
const settings = computed(() => props.step.settings ?? {})
const operations = [
  ['clone', 'Clone · 克隆'], ['checkout', 'Checkout · 切换引用'], ['new-branch', 'New Branch · 创建并切换分支'],
  ['pull', 'Pull · 快进拉取'], ['fetch', 'Fetch · 获取'], ['tag', 'Tag · 创建标签'],
  ['push', 'Push · 推送'], ['commit', 'Commit · 提交'], ['status', 'Status · 查看状态'],
] as const
const operation = computed(() => settings.value.operation || 'clone')
const mode = computed(() => settings.value.mode || 'docker')
const needsRemote = computed(() => ['pull', 'fetch', 'push'].includes(operation.value))
const credentialKind = computed(() => {
  if (props.step.component === 'act') return mode.value === 'remote' ? 'ssh' : ''
  return operation.value === 'clone' || needsRemote.value ? 'git' : ''
})
const choices = computed(() => props.credentials.filter(item => item.kind === credentialKind.value))

function set(key: string, value: string) {
  props.step.settings = { ...settings.value, [key]: value }
  if (!credentialKind.value) props.step.credentialId = ''
}
</script>

<template>
  <template v-if="step.component === 'git-vcs'">
    <el-form-item label="Git 操作">
      <el-select :model-value="operation" @update:model-value="set('operation', $event)">
        <el-option v-for="[value, label] in operations" :key="value" :value="value" :label="label" />
      </el-select>
    </el-form-item>
    <template v-if="operation === 'clone'">
      <el-form-item label="仓库地址" required>
        <ReferenceInput :model-value="settings.url" placeholder="HTTPS 或 SSH 仓库地址" @update:model-value="set('url', $event)" />
      </el-form-item>
      <el-form-item label="克隆到">
        <ReferenceInput :model-value="settings.destination" placeholder="留空使用步骤工作目录" @update:model-value="set('destination', $event)" />
        <small>目标目录须为空。可填写相对于步骤工作目录的子目录。</small>
      </el-form-item>
    </template>
    <el-form-item v-if="operation === 'clone' || operation === 'new-branch'" label="分支" :required="operation === 'new-branch'">
      <ReferenceInput :model-value="settings.branch" :placeholder="operation === 'clone' ? '留空使用仓库默认分支' : '新分支名称'"
        @update:model-value="set('branch', $event)" />
    </el-form-item>
    <el-form-item v-if="needsRemote" label="远程名称">
      <ReferenceInput :model-value="settings.remote" placeholder="origin" @update:model-value="set('remote', $event)" />
    </el-form-item>
    <el-form-item v-if="operation === 'tag'" label="标签名" required>
      <ReferenceInput :model-value="settings.tag" placeholder="例如 v1.2.3" @update:model-value="set('tag', $event)" />
    </el-form-item>
    <el-form-item v-if="needsRemote || ['checkout', 'new-branch', 'tag'].includes(operation)" label="引用" :required="operation === 'checkout'">
      <ReferenceInput :model-value="settings.ref" :placeholder="operation === 'push' ? '留空使用 Git 默认推送配置，或填写分支、标签、refspec' : '分支、标签或提交引用'"
        @update:model-value="set('ref', $event)" />
    </el-form-item>
    <el-form-item v-if="operation === 'commit' || operation === 'tag'" label="消息" :required="operation === 'commit'">
      <ReferenceInput :model-value="settings.message" :placeholder="operation === 'tag' ? '留空创建轻量标签' : '提交消息'"
        @update:model-value="set('message', $event)" />
    </el-form-item>
    <el-form-item v-if="operation === 'commit'" label="先暂存文件">
      <ReferenceInput :model-value="settings.paths" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }"
        placeholder="每行一个相对路径，. 表示整个工作目录" @update:model-value="set('paths', $event)" />
      <small>留空直接提交已暂存的内容。Git 提交人使用当前仓库配置。</small>
    </el-form-item>
  </template>
  <template v-else>
    <el-form-item label="Act 运行方式">
      <el-select :model-value="mode" @update:model-value="set('mode', $event)">
        <el-option value="host" label="Host · 本机" />
        <el-option value="docker" label="Docker · Linux 容器" />
        <el-option value="remote" label="Remote · SSH 主机" />
      </el-select>
    </el-form-item>
    <details class="act-notes">
      <summary>Act 兼容性与运行要求</summary>
      <p>Act 只能模拟部分 GitHub Actions 行为。OIDC、托管服务、依赖特定 runner 镜像的步骤和部分制品行为可能需要单独定制。</p>
      <p>Docker 模式运行 Linux 容器，darwin-universal 需要 macOS 本机或 macOS SSH 主机。默认 Linux 镜像仅含基础工具。Host 和 Remote 需自行准备工作流需要的工具。</p>
      <p>Remote 需要支持 SFTP 的 macOS 或 Linux SSH 主机，并同步项目文件。仅运行受信任的工作流。容器上传制品时，需要能访问 Act 的制品服务地址。</p>
      <p>配置文件支持 workflow、event、job、eventPath、inputs、matrix、platforms、architecture、artifacts、artifactAddress 和 artifactPort。inputs、matrix 和 platforms 使用 YAML 键值对。工作流和事件文件路径相对于项目根目录。</p>
    </details>
    <div class="form-grid">
      <el-form-item label="配置文件">
        <ReferenceInput :model-value="settings.config" placeholder="优先读取项目根目录 Act.yml" @update:model-value="set('config', $event)" />
      </el-form-item>
      <el-form-item label="工作流路径">
        <ReferenceInput :model-value="settings.workflow" placeholder="配置指定的路径或 .github/workflows" @update:model-value="set('workflow', $event)" />
      </el-form-item>
      <el-form-item label="触发事件">
        <ReferenceInput :model-value="settings.event" placeholder="例如 workflow_dispatch 或 push" @update:model-value="set('event', $event)" />
      </el-form-item>
      <el-form-item label="作业 ID">
        <ReferenceInput :model-value="settings.job" placeholder="留空运行匹配事件的作业" @update:model-value="set('job', $event)" />
      </el-form-item>
    </div>
    <el-form-item label="事件载荷文件">
      <ReferenceInput :model-value="settings.eventPath" placeholder="可选 JSON 文件，例如 .github/event.json" @update:model-value="set('eventPath', $event)" />
    </el-form-item>
    <div class="form-grid">
      <el-form-item label="工作流输入">
        <ReferenceInput :model-value="settings.inputs" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }"
          placeholder="每行 name=value" @update:model-value="set('inputs', $event)" />
      </el-form-item>
      <el-form-item label="矩阵选择">
        <ReferenceInput :model-value="settings.matrix" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }"
          placeholder="每行一项，例如 os=ubuntu-latest" @update:model-value="set('matrix', $event)" />
      </el-form-item>
    </div>
    <el-form-item v-if="mode === 'docker'" label="容器架构">
      <el-select :model-value="settings.architecture" clearable placeholder="跟随 Act 配置或 Docker 默认"
        @update:model-value="set('architecture', $event ?? '')">
        <el-option value="linux/amd64" /><el-option value="linux/arm64" />
      </el-select>
    </el-form-item>
    <el-form-item label="Runner 映射">
      <ReferenceInput :model-value="settings.platforms" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }"
        :placeholder="mode === 'docker' ? '每行一项，例如 ubuntu-latest=my-runner:latest' : '为动态 runner 补充映射，例如 macos-latest=-self-hosted'"
        @update:model-value="set('platforms', $event)" />
    </el-form-item>
    <div v-if="mode === 'remote'" class="form-grid">
      <el-form-item label="远程 Act 程序">
        <ReferenceInput :model-value="settings.remoteExecutable" placeholder="默认 act（SSH 主机的 PATH）" @update:model-value="set('remoteExecutable', $event)" />
      </el-form-item>
      <el-form-item label="远程数据目录">
        <ReferenceInput :model-value="settings.remoteDataDir" placeholder="默认 ~/.build-studio" @update:model-value="set('remoteDataDir', $event)" />
      </el-form-item>
    </div>
    <el-form-item label="归档上传到 Act 的制品">
      <el-select :model-value="settings.artifacts" clearable placeholder="跟随配置文件"
        @update:model-value="set('artifacts', $event ?? '')">
        <el-option value="true" label="启用并归档到本机" /><el-option value="false" label="关闭" />
      </el-select>
    </el-form-item>
    <div v-if="settings.artifacts !== 'false'" class="form-grid">
      <el-form-item label="制品服务地址">
        <ReferenceInput :model-value="settings.artifactAddress" placeholder="默认自动设置" @update:model-value="set('artifactAddress', $event)" />
      </el-form-item>
      <el-form-item label="制品服务端口">
        <ReferenceInput :model-value="settings.artifactPort" placeholder="默认使用临时端口" @update:model-value="set('artifactPort', $event)" />
      </el-form-item>
    </div>
  </template>
  <el-form-item v-if="credentialKind" :label="credentialKind === 'ssh' ? 'SSH 凭证' : 'HTTP / HTTPS 凭证'" :required="credentialKind === 'ssh'">
    <el-select v-model="step.credentialId" clearable filterable
      :placeholder="credentialKind === 'ssh' ? '选择已保存的 SSH 凭证' : '留空使用 Git 默认认证'">
      <el-option v-for="item in choices" :key="item.id" :value="item.id" :label="`${item.name} · ${item.host}`" />
    </el-select>
  </el-form-item>
</template>

<style scoped>
.act-notes { color: var(--muted); font-size: 12px; }
.act-notes summary { cursor: pointer; }
.act-notes p { margin: 7px 0; }
</style>

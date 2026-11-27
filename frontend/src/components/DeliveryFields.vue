<script setup lang="ts">
import { computed } from 'vue'
import { credentialKinds, type Credential, type Step } from '../studio'

const props = defineProps<{ step: Pick<Step, 'component' | 'settings' | 'credentialId'>; credentials: Credential[] }>()
const settings = computed(() => props.step.settings ?? {})
const credentialKind = computed(() => {
  switch (props.step.component) {
    case 'upload': return settings.value.protocol === 'sftp' ? 'ssh' : 'ftp'
    case 's3-upload': return 's3'
    case 'ssh': return 'ssh'
    case 'notify': return settings.value.channel === 'email' ? 'smtp' : ''
    case 'docker-build': case 'docker-push': return 'registry'
    default: return ''
  }
})
const matching = computed(() => props.credentials.filter(item => item.kind === credentialKind.value))

function update(key: string, value: string) {
  const previousKind = credentialKind.value
  props.step.settings = { ...settings.value, [key]: value }
  if (previousKind !== credentialKind.value) props.step.credentialId = ''
}
</script>

<template>
  <div v-if="step.component === 'upload'" class="form-stack">
    <el-form-item label="上传协议">
      <el-select :model-value="settings.protocol" @update:model-value="update('protocol', $event)">
        <el-option value="sftp" label="SFTP" /><el-option value="ftp" label="FTP" /><el-option value="ftps" label="FTPS（显式 TLS）" />
      </el-select>
      <small v-if="settings.protocol === 'ftp'">FTP 会以明文传输账号和文件。服务器支持时可选择 SFTP 或 FTPS。</small>
    </el-form-item>
    <el-form-item label="本地文件规则"><el-input :model-value="settings.source" placeholder="例如 dist/**/*" @update:model-value="update('source', $event)" /></el-form-item>
    <el-form-item label="远程目录">
      <el-input :model-value="settings.directory" placeholder="例如 /srv/releases" @update:model-value="update('directory', $event)" />
      <small>上传时保留文件相对于工作目录的路径。</small>
    </el-form-item>
  </div>
  <div v-if="step.component === 's3-upload'" class="form-stack">
    <el-form-item label="本地文件规则">
      <el-input :model-value="settings.source" placeholder="例如 dist/**/*" @update:model-value="update('source', $event)" />
      <small>使用相对于工作目录的 Glob。上传时保留匹配文件的相对路径。</small>
    </el-form-item>
    <div class="form-grid">
      <el-form-item label="存储桶"><el-input :model-value="settings.bucket" placeholder="例如 build-releases" @update:model-value="update('bucket', $event)" /></el-form-item>
      <el-form-item label="区域"><el-input :model-value="settings.region" placeholder="默认 us-east-1" @update:model-value="update('region', $event)" /></el-form-item>
    </div>
    <el-form-item label="对象键前缀"><el-input :model-value="settings.prefix" placeholder="可选，例如 releases/v1" @update:model-value="update('prefix', $event)" /></el-form-item>
  </div>
  <el-form-item v-if="step.component === 'ssh'" label="远程命令">
    <el-input :model-value="settings.script" type="textarea" :autosize="{ minRows: 3, maxRows: 12 }" resize="none" placeholder="在目标服务器上运行的命令" @update:model-value="update('script', $event)" />
  </el-form-item>
  <div v-if="step.component === 'notify'" class="form-stack">
    <el-form-item label="通知方式"><el-select :model-value="settings.channel" @update:model-value="update('channel', $event)">
      <el-option value="desktop" label="桌面弹窗" /><el-option value="email" label="邮件" />
    </el-select></el-form-item>
    <template v-if="settings.channel === 'email'">
      <el-form-item label="SMTP 加密"><el-select :model-value="settings.smtpMode" @update:model-value="update('smtpMode', $event)">
        <el-option value="starttls" label="STARTTLS（默认 587）" /><el-option value="tls" label="TLS（默认 465）" />
      </el-select></el-form-item>
      <div class="form-grid">
        <el-form-item label="发件人"><el-input :model-value="settings.from" @update:model-value="update('from', $event)" /></el-form-item>
        <el-form-item label="收件人"><el-input :model-value="settings.to" placeholder="多个地址用逗号分隔" @update:model-value="update('to', $event)" /></el-form-item>
      </div>
    </template>
    <el-form-item label="通知标题"><el-input :model-value="settings.title" @update:model-value="update('title', $event)" /></el-form-item>
    <el-form-item label="通知正文"><el-input :model-value="settings.message" type="textarea" :autosize="{ minRows: 2, maxRows: 12 }" resize="none" @update:model-value="update('message', $event)" /></el-form-item>
  </div>
  <el-form-item v-if="step.component === 'docker-build' || step.component === 'docker-push'" label="镜像名称">
    <el-input :model-value="settings.image" placeholder="例如 harbor.example.com/team/app:latest" @update:model-value="update('image', $event)" />
  </el-form-item>
  <div v-if="step.component === 'docker-build'" class="form-grid">
    <el-form-item label="构建上下文"><el-input :model-value="settings.context" placeholder="默认 ." @update:model-value="update('context', $event)" /></el-form-item>
    <el-form-item label="Dockerfile 路径"><el-input :model-value="settings.dockerfile" placeholder="默认使用上下文中的 Dockerfile" @update:model-value="update('dockerfile', $event)" /></el-form-item>
  </div>
  <el-form-item v-if="credentialKind" :label="credentialKinds[credentialKind] + ' 凭证'">
    <el-select v-model="step.credentialId" filterable placeholder="选择凭证">
      <el-option v-if="credentialKind === 'registry'" value="" label="使用 Docker 默认认证" />
      <el-option v-if="step.credentialId && !matching.some(item => item.id === step.credentialId)" :value="step.credentialId" label="凭证不可用" disabled />
      <el-option v-for="item in matching" :key="item.id" :label="item.host ? item.name + ' · ' + item.host : item.name" :value="item.id" />
    </el-select>
    <small v-if="!matching.length && credentialKind !== 'registry'">请先在「凭证管理」中新增对应凭证。</small>
  </el-form-item>
</template>

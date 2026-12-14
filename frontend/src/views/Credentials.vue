<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import type { FormInstance } from 'element-plus'
import { KeyRound, Plus, Terminal, Trash2 } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import SshCredentialCommands from '../components/SshCredentialCommands.vue'
import { api, credentialKinds, errorText, requiredField, useStudio, type Credential, type CredentialRequest } from '../studio'

const store = useStudio()
const items = ref<Credential[]>([])
const draft = ref<CredentialRequest>()
const removal = ref<Credential>()
const form = ref<FormInstance>()
const busy = ref(false)
const problem = ref('')
const sshCredential = computed(() => draft.value?.credential.kind === 'ssh')
const s3Credential = computed(() => draft.value?.credential.kind === 's3')
const usernameLabel = computed(() => s3Credential.value ? 'Access Key ID' : '用户名')
const secretLabel = computed(() => s3Credential.value ? 'Secret Access Key' : '密码或令牌')

async function load() {
  try {
    items.value = await api.Credentials() ?? []
  } catch (error) {
    problem.value = errorText(error)
  }
}
onMounted(load)

function edit(id?: string) {
  const item = items.value.find(entry => entry.id === id)
  draft.value = { credential: item ? { ...item } : { id: '', name: '', kind: 'ssh', host: '', username: '', auth: 'password', hostKey: '', revision: '' }, secret: '', passphrase: '', sessionToken: '' }
  problem.value = ''
}

async function save() {
  if (!draft.value || busy.value) return
  busy.value = true
  problem.value = ''
  try {
    if (!await form.value?.validate().catch(() => false)) return
    await api.SaveCredential(draft.value)
    draft.value = undefined
    await load()
    store.tell('凭证已保存')
  } catch (error) {
    problem.value = errorText(error)
  } finally {
    busy.value = false
  }
}

async function remove() {
  if (!removal.value || busy.value) return
  busy.value = true
  problem.value = ''
  try {
    await api.DeleteCredential(removal.value.id)
    removal.value = undefined
    await load()
    store.tell('凭证已删除')
  } catch (error) {
    problem.value = errorText(error)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="page">
    <header class="page-heading">
      <div><h1>凭证管理</h1><p>管理流水线、Git 导入和 SSH 终端使用的连接凭证。</p></div>
      <el-button type="primary" @click="edit()"><Plus :size="16" />新增凭证</el-button>
    </header>
    <div v-if="problem && !draft && !removal" class="inline-error" role="alert">{{ problem }}</div>
    <section class="card">
      <div v-if="!items.length" class="empty-state"><span class="empty-icon"><KeyRound :size="24" /></span><strong>暂无凭证</strong></div>
      <el-table v-else :data="items" row-key="id" class="studio-table">
        <el-table-column prop="name" label="名称" min-width="130" show-overflow-tooltip />
        <el-table-column label="类型" min-width="124"><template #default="{ row }"><el-tag size="small">{{ credentialKinds[row.kind] }}</el-tag></template></el-table-column>
        <el-table-column label="主机 / 端点" min-width="125" show-overflow-tooltip>
          <template #default="{ row }">{{ row.host || (row.kind === 's3' ? 'AWS S3' : '') }}</template>
        </el-table-column>
        <el-table-column prop="username" label="用户名 / Access Key ID" min-width="140" show-overflow-tooltip />
        <el-table-column label="操作" width="158">
          <template #default="{ row }"><div class="row-actions">
            <RouterLink v-if="row.kind === 'ssh'" class="text-link" title="打开 SSH 终端" :aria-label="'打开 SSH 终端 · ' + row.name"
              :to="{ path: '/ssh-shell', query: { credential: row.id } }"><Terminal :size="16" /></RouterLink>
            <el-button text type="primary" @click="edit(row.id)">编辑</el-button>
            <el-button class="icon-button" text type="danger" aria-label="删除凭证" title="删除凭证" @click="removal = items.find(item => item.id === row.id); problem = ''"><Trash2 :size="16" /></el-button>
          </div></template>
        </el-table-column>
      </el-table>
    </section>
  </div>
  <Modal v-if="draft" :title="draft.credential.id ? '编辑凭证' : '新增凭证'" :busy="busy"
    :width="sshCredential ? 'min(910px, calc(100vw - 40px))' : undefined" @close="draft = undefined; problem = ''">
    <div :class="{ 'with-commands': sshCredential }">
      <el-form id="credential-form" ref="form" :model="draft" :disabled="busy" label-position="top" class="form-stack" @submit.prevent="save">
        <div class="form-grid">
          <el-form-item label="名称" prop="credential.name" :rules="requiredField('名称')"><el-input v-model="draft.credential.name" /></el-form-item>
          <el-form-item label="凭证类型"><el-select v-model="draft.credential.kind" :disabled="!!draft.credential.id">
            <el-option v-for="(label, kind) in credentialKinds" :key="kind" :label="label" :value="kind" />
          </el-select></el-form-item>
        </div>
        <div v-if="draft.credential.kind !== 'generic'" class="form-grid">
          <el-form-item :label="s3Credential ? 'S3 端点' : '主机'" prop="credential.host" :rules="s3Credential ? undefined : requiredField('主机')">
            <el-input v-model="draft.credential.host" :placeholder="s3Credential ? '留空使用 AWS S3' : '主机名或主机名:端口'" />
            <small v-if="s3Credential">兼容存储填写端点，例如 http://minio:9000。</small>
          </el-form-item>
          <el-form-item :label="usernameLabel" prop="credential.username" :rules="requiredField(usernameLabel)">
            <el-input v-model="draft.credential.username" />
          </el-form-item>
        </div>
        <template v-if="sshCredential">
          <el-form-item label="认证方式"><el-select v-model="draft.credential.auth">
            <el-option value="password" label="密码" /><el-option value="key" label="SSH 私钥" />
          </el-select></el-form-item>
          <el-form-item label="SSH 主机指纹">
            <el-input v-model="draft.credential.hostKey" placeholder="SHA256:…" />
            <small>留空时使用本机 known_hosts 验证服务器。</small>
          </el-form-item>
        </template>
        <template v-if="sshCredential && draft.credential.auth === 'key'">
          <el-form-item label="SSH 私钥" prop="secret" :rules="draft.credential.id ? undefined : requiredField('SSH 私钥')">
            <el-input v-model="draft.secret" type="textarea" :autosize="{ minRows: 4, maxRows: 12 }" resize="none" :placeholder="draft.credential.id ? '留空保留原私钥' : '粘贴 OpenSSH 或 PEM 私钥'" autocomplete="off" />
          </el-form-item>
          <el-form-item label="私钥口令"><el-input v-model="draft.passphrase" type="password" autocomplete="new-password" placeholder="填写新私钥时可选" /></el-form-item>
        </template>
        <el-form-item v-else :label="secretLabel" prop="secret" :rules="draft.credential.id ? undefined : requiredField(secretLabel)">
          <el-input v-model="draft.secret" type="password" autocomplete="new-password" :placeholder="draft.credential.id ? (s3Credential ? '留空保留原密钥' : '留空保留原密码或令牌') : ''" />
        </el-form-item>
        <el-form-item v-if="s3Credential" label="Session Token">
          <el-input v-model="draft.sessionToken" type="password" autocomplete="new-password" placeholder="使用临时凭证时填写" />
          <small v-if="draft.credential.id">更新临时凭证时，请同时填写 Secret Access Key 和 Session Token。</small>
        </el-form-item>
        <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
      </el-form>
      <SshCredentialCommands v-if="sshCredential" :host="draft.credential.host" :username="draft.credential.username" :auth="draft.credential.auth" />
    </div>
    <template #footer><div class="row-actions dialog-footer-actions"><el-button :disabled="busy" @click="draft = undefined; problem = ''">取消</el-button><el-button type="primary" native-type="submit" form="credential-form" :loading="busy">保存凭证</el-button></div></template>
  </Modal>
  <Modal v-if="removal" title="删除凭证" :busy="busy" @close="removal = undefined; problem = ''">
    <p>永久删除「{{ removal.name }}」？</p>
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <template #footer><div class="row-actions dialog-footer-actions"><el-button :disabled="busy" @click="removal = undefined; problem = ''">取消</el-button><el-button type="danger" :loading="busy" @click="remove">删除</el-button></div></template>
  </Modal>
</template>

<style scoped>
.with-commands { display: grid; grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr); gap: 22px; align-items: start; }
@media (max-width: 780px) {
  .with-commands { grid-template-columns: minmax(0, 1fr); }
}
</style>

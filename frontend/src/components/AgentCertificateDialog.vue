<script setup lang="ts">
import { ref, shallowRef } from 'vue'
import { CircleCheck, Copy, FileKey2, ShieldCheck } from 'lucide-vue-next'
import { api, copyText, errorText, useStudio, type AgentCertificate } from '../studio'
import Modal from './Modal.vue'

const props = defineProps<{ address: string, forNode: boolean }>()
const emit = defineEmits<{ close: [], apply: [certificate: AgentCertificate, address: string] }>()
const store = useStudio()
const host = ref(props.address)
const result = shallowRef<AgentCertificate>()
const problem = ref('')
const busy = ref(false)

async function generate() {
  if (busy.value || !host.value.trim()) return
  busy.value = true
  problem.value = ''
  try {
    result.value = await api.GenerateAgentCertificate(host.value.trim()) ?? undefined
  } catch (error) { problem.value = errorText(error) }
  finally { busy.value = false }
}

async function copyPath(path: string) {
  try {
    await copyText(path)
    store.tell('文件路径已复制')
  } catch (error) { problem.value = errorText(error) }
}

function apply() {
  if (!result.value) return
  const name = result.value.host
  const value = host.value.trim()
  const authority = name.includes(':') ? '[' + name + ']' : name
  const port = value.split(':').length > 2 && !value.includes(']') && !value.includes('://')
    ? '' : value.match(/:(\d+)\/?$/)?.[1]
  const suffix = port ? ':' + port : /^https?:\/\//i.test(value) ? '' : ':18765'
  emit('apply', result.value, 'https://' + authority + suffix)
}
</script>

<template>
  <Modal title="生成 Agent 证书" :busy="busy" @close="emit('close')">
    <div class="form-stack">
      <template v-if="!result">
        <div class="notice"><ShieldCheck :size="19" /><p>为单个节点生成有效期一年的自签名 HTTPS 证书。绑定后只对此节点生效，系统信任设置保持不变。</p></div>
        <el-form label-position="top" @submit.prevent="generate">
          <el-form-item label="访问域名或 IP">
            <el-input v-model="host" :disabled="busy" placeholder="例如 builder.example.com 或 192.168.1.20" autofocus />
            <small>请使用桌面端连接的主机名或 IP，也可以粘贴完整的 Agent 地址。</small>
          </el-form-item>
        </el-form>
        <p>选择保存目录后，会在新的子目录中生成 <code>server.crt</code> 和 <code>server.key</code>。请妥善保管私钥。</p>
      </template>
      <template v-else>
        <div class="notice success"><CircleCheck :size="19" /><div><strong>{{ result.host }} 的证书已生成</strong><p>有效期至 {{ new Date(result.expiresAt).toLocaleDateString('zh-CN') }}</p></div></div>
        <div v-for="file in [{ label: '服务器证书', path: result.certificatePath }, { label: '私钥', path: result.keyPath }]" :key="file.label" class="file">
          <strong>{{ file.label }}</strong><code>{{ file.path }}</code>
          <el-button text class="icon-button" :title="'复制' + file.label + '路径'" :aria-label="'复制' + file.label + '路径'" @click="copyPath(file.path)"><Copy :size="15" /></el-button>
        </div>
        <div class="fingerprint">证书指纹 <code>{{ result.fingerprint }}</code></div>
        <p>将这两个文件安全传到服务器。在 <code>agent.json</code> 中把 <code>tlsCertFile</code> 和 <code>tlsKeyFile</code> 分别设为证书和私钥的服务器绝对路径，然后重启 Agent。</p>
        <p>选择使用证书后，请核对 HTTPS 地址并保存节点。</p>
      </template>
      <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    </div>
    <template #footer><div class="row-actions dialog-footer-actions">
      <el-button :disabled="busy" @click="emit('close')">{{ result ? '完成' : '取消' }}</el-button>
      <el-button v-if="!result" type="primary" :disabled="!host.trim()" :loading="busy" @click="generate"><FileKey2 :size="15" />生成并保存</el-button>
      <el-button v-else type="primary" @click="apply">{{ forNode ? '用于此节点' : '用于添加节点' }}</el-button>
    </div></template>
  </Modal>
</template>

<style scoped lang="scss">
.form-stack { font-size: 13px; line-height: 1.7; overflow-wrap: anywhere; }
.notice { display: flex; align-items: flex-start; gap: 10px; padding: 13px; border-radius: 9px; background: #f3f1ff; color: #544a9f; }
.notice svg { flex: none; margin-top: 2px; }
.success { color: #137453; background: #e6f7ef; }
.file { display: grid; grid-template-columns: 70px minmax(0, 1fr) auto; align-items: center; gap: 8px; }
code { font-size: 12px; }
small, .fingerprint { color: var(--muted); line-height: 1.6; }
small { margin-top: 6px; }
</style>

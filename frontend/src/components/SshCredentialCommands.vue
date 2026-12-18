<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Check, Copy, Terminal } from 'lucide-vue-next'
import { copyText, errorText } from '../studio'

const props = defineProps<{ host: string; username: string; auth: string; algorithm?: string }>()
const sections = ['连接', '指纹与密钥', 'SFTP 文件'] as const
const current = ref<typeof sections[number]>('连接')
const copied = ref('')
const error = ref('')
let timer: ReturnType<typeof setTimeout>

const lastAlgorithm = ref('')
watch(() => props.host, () => { lastAlgorithm.value = '' })
watch(() => props.algorithm, value => {
  if (!value) return
  lastAlgorithm.value = value
  current.value = '指纹与密钥'
})

// 只把可直接作为命令行参数的目标代入示例。IPv6 用方括号区分地址和端口。
const connection = computed(() => {
  const host = props.host.trim()
  const user = props.username.trim()
  const target = /^([a-z\d_][a-z\d._-]*|\[[a-f\d:.]+\])(?::(\d{1,5}))?$/i.exec(host)
  const port = Number(target?.[2] ?? 22)
  const hostname = target?.[1] ?? ''
  const ipv6 = hostname.startsWith('[')
  let issue = ''
  if (host && (!target || !port || port > 65535)) {
    issue = '请检查主机和端口。IPv6 格式示例为 [2001:db8::1]:2222。'
  } else if (ipv6) {
    try { new URL('https://' + hostname) }
    catch { issue = '请检查方括号内的 IPv6 地址。' }
  }
  if (!issue && user && !/^[a-z\d_][a-z\d._-]*$/i.test(user)) {
    issue = '用户名含特殊字符，请在本地终端手动填写。'
  }
  if (issue) return { issue, commands: [], example: true }

  const example = !host || !user
  const identity = props.auth === 'key' ? ' -i ~/.ssh/id_ed25519' : ''
  const destination = example ? 'user@example.com' : user + '@' + hostname
  const sshHost = !example && ipv6 ? user + '@' + hostname.slice(1, -1) : destination
  const sftpHost = !example && ipv6 ? '"' + destination + '"' : destination
  const explicitPort = !example && !!target?.[2]
  return {
    issue, example,
    commands: [
      ['登录 SSH', 'ssh' + (explicitPort ? ' -p ' + port : '') + identity + ' ' + sshHost],
      ['连接 SFTP', 'sftp' + (explicitPort ? ' -P ' + port : '') + identity + ' ' + sftpHost],
    ],
  }
})

const examples = computed(() => {
  switch (current.value) {
    case '指纹与密钥': {
      const algorithm = lastAlgorithm.value
      const type = !algorithm || algorithm === 'ssh-ed25519' ? 'ed25519'
        : algorithm === 'ssh-rsa' ? 'rsa'
        : /^ecdsa-sha2-nistp(256|384|521)$/.test(algorithm) ? 'ecdsa' : ''
      if (!type) return { help: '请向服务器管理员核对 ' + algorithm + ' 主机指纹。', commands: [] }
      const file = 'ssh_host_' + type + '_key.pub'
      return {
        help: (algorithm ? '最近获取的密钥类型为 ' + algorithm + '。' : '下方以 Ed25519 为例。') +
          '请在服务器控制台核对主机公钥，比较以 SHA256: 开头的完整指纹。',
        commands: [
          ['主机指纹 · Linux / macOS', 'ssh-keygen -lf /etc/ssh/' + file + ' -E sha256'],
          ['主机指纹 · Windows PowerShell', 'ssh-keygen -lf "$env:ProgramData\\ssh\\' + file + '" -E sha256'],
          ['在本机生成密钥对', 'ssh-keygen -t ed25519'],
          ['在本机查看公钥', 'ssh-keygen -y -f ~/.ssh/id_ed25519'],
        ],
      }
    }
    case 'SFTP 文件':
      return {
        help: '在 sftp> 提示符下使用。上传或下载前，请替换示例文件名并检查目标路径。',
        commands: [
          ['当前远程目录', 'pwd'], ['列出文件', 'ls -la'],
          ['上传到当前目录', 'put ./local.txt'], ['下载到本机', 'get remote.txt'],
        ],
      }
    case '连接':
      return {
        help: connection.value.issue || (connection.value.example ? '填写主机和用户名后，示例会自动更新。' : '在本机终端中使用。') +
          (props.auth === 'key' ? '请将 -i 后的路径换成本机私钥路径。' : '登录时按提示输入密码。'),
        commands: connection.value.commands,
      }
  }
})

async function copy(command: string) {
  error.value = ''
  try {
    await copyText(command)
    copied.value = command
    clearTimeout(timer)
    timer = setTimeout(() => { copied.value = '' }, 1800)
  } catch (reason) {
    error.value = errorText(reason)
  }
}

onUnmounted(() => clearTimeout(timer))
</script>

<template>
  <aside class="commands" aria-label="SSH / SFTP 常用命令">
    <h3><Terminal :size="16" />常用命令</h3>
    <div class="sections" role="group" aria-label="命令分类">
      <button v-for="section in sections" :key="section" type="button" :aria-pressed="current === section"
        @click="current = section; error = ''">{{ section }}</button>
    </div>
    <p>{{ examples.help }}</p>
    <div v-for="[label, command] in examples.commands" :key="label" class="snippet">
      <div>{{ label }}</div>
      <code>{{ command }}</code>
      <button type="button" :title="'复制' + label" :aria-label="'复制' + label" :class="{ copied: copied === command }" @click="copy(command)">
        <Check v-if="copied === command" :size="15" /><Copy v-else :size="15" />
      </button>
    </div>
    <div v-if="error" class="inline-error" role="alert">{{ error }}</div>
    <small role="status">{{ copied ? '命令已复制' : '点击复制，命令不会自动执行。' }}</small>
  </aside>
</template>

<style scoped lang="scss">
.commands {
  display: grid; grid-template-columns: minmax(0, 1fr); gap: 11px; padding: 15px;
  background: var(--canvas); border: 1px solid var(--line); border-radius: 11px; font-size: 12px;
}
h3 { display: flex; align-items: center; gap: 7px; font-size: 14px; }
h3 svg { color: var(--accent); }
p, small { line-height: 1.6; color: var(--muted); }
small { font-size: 11px; }
button { border: 0; border-radius: 6px; background: transparent; color: var(--muted); }
button:hover { color: var(--accent-dark); }
.sections {
  padding: 3px; display: flex; background: #e9ebf4; border-radius: 8px;
  button { flex: 1; padding: 6px 3px; white-space: nowrap; }
  [aria-pressed=true] { color: var(--accent-dark); background: white; box-shadow: var(--shadow); font-weight: 650; }
}
.snippet {
  display: grid; align-items: center; grid-template-columns: minmax(0, 1fr) 30px; gap: 4px 8px;
  padding: 10px 8px 10px 12px; border-radius: 8px; border: 1px solid var(--line); background: white;
  div { font-weight: 650; }
  code { overflow-wrap: anywhere; color: #475372; line-height: 1.45; user-select: all; }
  button { grid-column: 2; grid-row: 1 / span 2; display: grid; place-items: center; height: 30px; }
  button:hover { background: #f3f1ff; }
  .copied { color: #168360; }
}
</style>

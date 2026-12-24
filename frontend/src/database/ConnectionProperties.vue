<script setup lang="ts">
import { computed } from 'vue'
import { Eye } from 'lucide-vue-next'
import Modal from '../components/Modal.vue'
import type { Session } from './workspace'
import { localDatabaseID } from './api'
import { connectionEngineName } from './connection'
import { poolFields, poolValues } from './connectionPool'
import { connectionTemplate, profileEngine } from './engineTemplate'
import { scopeNames } from './dialect'
import DbEngineIcon from './DbEngineIcon.vue'

const props = defineProps<{ session: Session, agent: string }>()
const emit = defineEmits<{ close: [] }>()
const profile = computed(() => props.session.profile)
const info = computed(() => props.session.connection)
const engine = computed(() => profileEngine(profile.value))
const file = computed(() => connectionTemplate(engine.value).file)
const pool = computed(() => poolValues(profile.value.pool))
const location = computed(() => profile.value.agentId === localDatabaseID ? '本机直连' : 'Agent · ' + props.agent)
const status = computed(() => props.session.expired ? '已断开' : props.session.closing ? '正在断开' : '已连接')
const limit = computed(() => info.value.pooled && !file.value ? info.value.maxConnections || pool.value.maxConnections : 1)
const scope = computed(() => scopeNames(engine.value, info.value).join(' / ') || '未指定')
// Only show display fields. Never bind the saved profile, raw JDBC properties
// or certificate contents to an editable form.
const options = computed(() => Object.keys(profile.value.options ?? {}).join('、'))
</script>

<template>
  <Modal title="连接属性" width="min(560px, calc(100vw - 40px))" @close="emit('close')">
    <div class="properties">
      <header>
        <DbEngineIcon :engine="engine" :size="30" />
        <div><strong>{{ profile.name }}</strong><small>{{ connectionEngineName(profile) }} · {{ location }}</small></div>
        <span><Eye :size="14" />只读查看</span>
      </header>
      <section>
        <h3>连接配置</h3>
        <dl>
          <template v-if="profile.group"><dt>分组</dt><dd>{{ profile.group }}</dd></template>
          <template v-if="!file">
            <dt>主机</dt><dd>{{ profile.host }}</dd>
            <dt>端口</dt><dd>{{ profile.port || '默认' }}</dd>
          </template>
          <dt>{{ file ? '数据库文件' : '默认数据库' }}</dt><dd>{{ profile.database || '未指定' }}</dd>
          <template v-if="profile.user"><dt>用户名</dt><dd>{{ profile.user }}</dd></template>
          <dt>驱动</dt><dd>{{ profile.driverId }}</dd>
          <template v-if="!file">
            <dt>数据库 TLS</dt><dd>{{ profile.ssl ? (profile.trustedCertificate ? '已开启，指定可信证书' : '已开启') : '未开启' }}</dd>
          </template>
          <template v-if="engine === 'redis'">
            <dt>连接模式</dt><dd>{{ profile.options?.redisMode === 'cluster' ? 'Cluster 集群' : profile.options?.redisMode === 'sentinel' ? 'Sentinel 哨兵' : '单机' }}</dd>
            <template v-if="profile.options?.redisMaster"><dt>主节点名称</dt><dd>{{ profile.options.redisMaster }}</dd></template>
            <template v-if="profile.options?.redisNodes"><dt>其他节点</dt><dd>{{ profile.options.redisNodes }}</dd></template>
          </template>
          <template v-else-if="options"><dt>附加参数名</dt><dd>{{ options }}</dd></template>
        </dl>
      </section>
      <section>
        <h3>当前会话</h3>
        <dl>
          <dt>连接状态</dt><dd>{{ status }} · {{ profile.readOnly || info.readOnly ? '只读模式' : '读写模式' }}</dd>
          <dt>数据库版本</dt><dd>{{ [info.product, info.version].filter(Boolean).join(' ') || '未知' }}</dd>
          <dt>当前范围</dt><dd>{{ scope }}</dd>
          <dt>事务</dt><dd>{{ session.transaction || session.independentTransaction ? '事务中' : '自动提交' }}</dd>
          <dt>连接上限</dt><dd>{{ limit }} 个</dd>
          <dt>断线恢复</dt><dd>{{ pool.disableReconnect || profile.database === ':memory:' ? '手动重连' : '自动重连' }}</dd>
        </dl>
        <details v-if="info.pooled">
          <summary>连接超时设置</summary>
          <dl>
            <template v-for="field in poolFields.slice(1)" :key="field.key">
              <template v-if="field.key !== 'idleMinutes' || limit > 1">
                <dt>{{ field.label }}</dt><dd>{{ pool[field.key] }} {{ field.unit }}</dd>
              </template>
            </template>
          </dl>
        </details>
      </section>
    </div>
    <template #footer><el-button type="primary" @click="emit('close')">关闭</el-button></template>
  </Modal>
</template>

<style scoped>
.properties { max-height: 60vh; overflow: auto; color: var(--text); font-size: 13px; user-select: text; overflow-wrap: anywhere; }
header { display: flex; align-items: center; gap: 12px; padding: 13px 15px; background: var(--canvas); border-radius: 8px; }
header div { flex: 1; min-width: 0; }
strong { font-size: 15px; }
small { display: block; margin-top: 4px; color: var(--muted); font-size: 12px; }
header span { display: flex; align-items: center; gap: 4px; color: var(--accent-dark); font-size: 12px; }
section { padding: 14px 4px 0; }
section + section { border-top: 1px solid var(--line); margin-top: 14px; }
h3 { margin: 0; font-size: 13px; font-weight: 600; }
dl { display: grid; grid-template-columns: 102px minmax(0, 1fr); margin: 9px 0 0; gap: 7px; line-height: 1.5; }
dt { color: var(--muted); }
dd { margin: 0; }
summary { margin-top: 10px; color: var(--accent-dark); cursor: pointer; }
</style>

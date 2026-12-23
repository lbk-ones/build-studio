<script setup lang="ts">
import { computed } from 'vue'
import { CircleAlert, GitBranch, LoaderCircle, X } from 'lucide-vue-next'
import { connectionMatches, connectionEngineName } from './connection'
import { profileEngine } from './engineTemplate'
import DbEngineIcon from './DbEngineIcon.vue'
import TabStrip from './TabStrip.vue'
import type { Session } from './workspace'

const props = defineProps<{
  modelValue: string
  sessions: Session[]
  active: boolean
  agentName: (id: string) => string
}>()
const emit = defineEmits<{ 'update:modelValue': [id: string], disconnect: [session: Session] }>()
const current = computed(() => props.sessions.find(item => item.profile.id === props.modelValue))
const tabStop = computed(() => props.modelValue || props.sessions[0]?.profile.id)
function matches({ profile: p }: Session, needle: string) {
  return connectionMatches(p, needle) ||
    [p.name, p.database, p.host, props.agentName(p.agentId)].some(value => value?.toLowerCase().includes(needle))
}
</script>

<template>
  <TabStrip :items="sessions" :current="current" :active="active" :id-of="item => item.profile.id"
    :title-of="({ profile }) => [profile.name, profile.driverId, agentName(profile.agentId)].join(' · ')"
    :matches-text="matches" @select="item => emit('update:modelValue', item.profile.id)">
    <template #default="{ choose, tabKey }">
      <div v-for="(item, index) in sessions" :key="item.profile.id" :aria-selected="item.profile.id === modelValue"
        :title="[item.profile.name, agentName(item.profile.agentId), item.profile.driverId].join(' · ')"
        class="session-chip" :tabindex="item.profile.id === tabStop ? 0 : -1" role="tab"
        @click="choose(item)" @keydown.self="tabKey($event, index)">
        <LoaderCircle v-if="item.busy || item.closing" :size="13" class="db-spin" />
        <CircleAlert v-else-if="item.expired" :size="14" class="expired" aria-label="已断开" />
        <i v-else class="session-dot" :style="{ backgroundColor: item.profile.color || '#159469' }" />
        <DbEngineIcon :engine="profileEngine(item.profile)" :size="15" />
        <span class="truncate">{{ item.profile.name }}</span>
        <GitBranch v-if="(item.transaction || item.independentTransaction) && !item.expired" class="transaction" :size="13" aria-label="事务中" />
        <button class="db-btn" :disabled="!!item.busy || item.closing" :tabindex="item.profile.id === tabStop ? 0 : -1"
          :aria-label="'断开 ' + item.profile.name" title="断开连接" @click.stop="emit('disconnect', item)"><X :size="13" /></button>
      </div>
    </template>
    <template #option="{ item: { profile, busy, closing, expired, transaction, independentTransaction } }">
      <DbEngineIcon :engine="profileEngine(profile)" :size="19" />
      <span class="identity">
        <b class="truncate">{{ profile.name }}</b>
        <small class="truncate">{{ connectionEngineName(profile) }} · {{ agentName(profile.agentId) }}</small>
      </span>
      <span v-if="closing">断开中</span>
      <span v-else-if="expired" class="expired"><CircleAlert :size="13" />已断开</span>
      <span v-else-if="transaction || independentTransaction" class="transaction"><GitBranch :size="13" />事务中</span>
      <span v-else-if="busy"><LoaderCircle :size="13" class="db-spin" />执行中</span>
    </template>
  </TabStrip>
</template>

<style scoped>
.session-chip:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
.identity b { font-size: 13px; font-weight: 600; }
.identity small { font-size: 11px; }
</style>

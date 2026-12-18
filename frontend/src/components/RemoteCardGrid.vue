<script lang="ts">
export type RemoteCardItem = {
  id: string
  name: string
  address: string
  status: string
  tone?: 'success' | 'neutral' | 'warning' | 'primary'
  detail: string
  busy?: boolean
  action?: string
  disabled?: boolean
}
</script>

<script setup lang="ts" generic="Item extends RemoteCardItem">
import { ArrowUpRight, LoaderCircle, Server, SquareTerminal, Terminal } from 'lucide-vue-next'

defineProps<{
  items: Item[]
  kind: 'agent' | 'shell' | 'ssh'
  action: string
  disabled?: boolean
  selected?: string
  checked?: ReadonlySet<string>
}>()
defineEmits<{ open: [id: string] }>()
const icons = { agent: Server, shell: Terminal, ssh: SquareTerminal }
</script>

<template>
  <div class="remote-cards" :data-kind="kind">
    <article v-for="item in items" :key="item.id" class="remote-card card"
      :class="{ highlighted: selected === item.id || checked?.has(item.id), unavailable: disabled || item.disabled || item.busy }">
      <div class="identity">
        <span class="marker"><component :is="icons[kind]" :size="18" /></span>
        <div class="heading">
          <div class="name-line">
            <h3 class="truncate" :title="item.name">{{ item.name }}</h3>
            <span class="state" :data-tone="item.tone || 'neutral'">
              <LoaderCircle v-if="item.busy" :size="12" class="pending" /><i v-else />{{ item.status }}
            </span>
          </div>
          <code class="truncate" :title="item.address">{{ item.address }}</code>
        </div>
      </div>
      <slot name="meta" :item="item" />
      <div class="card-foot">
        <span class="detail truncate" :title="item.detail">{{ item.detail }}</span>
        <div v-if="$slots.actions" class="actions"><slot name="actions" :id="item.id" /></div>
        <button v-if="!item.busy" type="button" :aria-label="(item.action || action) + ' · ' + item.name" :title="item.name + ' · ' + item.address"
          :disabled="disabled || item.disabled" @click="$emit('open', item.id)">
          {{ item.action || action }}<ArrowUpRight :size="14" />
        </button>
      </div>
    </article>
  </div>
</template>

<style scoped lang="scss">
.remote-cards {
  display: grid; align-content: start; gap: 13px; min-width: 0;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 272px), 1fr));
}
.remote-card {
  position: relative; isolation: isolate; display: flex; flex-direction: column; justify-content: space-between;
  padding: 15px 15px 8px; transition: border-color .15s, box-shadow .15s;
  &:not(.unavailable):hover, &:focus-within, &.highlighted {
    border-color: #bcb3f8; box-shadow: 0 3px 12px rgb(63 43 152 / 8%);
  }
  &.highlighted { background: #faf9ff; }
}
.identity, .name-line, .state, .card-foot, .card-foot button, .actions { display: flex; align-items: center; }
.identity { gap: 11px; }
.marker { flex: none; display: grid; place-items: center; width: 36px; height: 36px; color: #6554d7; background: #f0edff; border-radius: 10px; }
[data-kind=shell] .marker { color: #147761; background: #e5f7f1; }
[data-kind=ssh] .marker { color: #4165c2; background: #eaf0ff; }
.heading { flex: 1; min-width: 0; }
.name-line { gap: 6px; justify-content: space-between; }
.name-line h3 { font-size: 14px; line-height: 20px; }
.heading code { display: block; margin-top: 5px; line-height: 16px; color: var(--muted); font-size: 12px; }
.state {
  flex: none; padding: 3px 7px; gap: 5px; border-radius: 6px; font-size: 11px; color: #656f85; background: #f0f2f7;
  &[data-tone=success] { color: #137453; background: #e6f7ef; }
  &[data-tone=warning] { color: #8f5c18; background: #fff3de; }
  &[data-tone=primary] { color: #5947bc; background: #f0edff; }
  i { width: 6px; height: 6px; background: currentColor; border-radius: 50%; }
}
.pending { animation: spin 1s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
.card-foot { border-top: 1px solid #eff0f6; margin-top: 13px; padding-top: 7px; min-height: 34px; gap: 7px; font-size: 12px; }
.detail { margin-right: auto; color: var(--muted); font-size: 11px; }
.actions { position: relative; z-index: 2; flex: none; }
.card-foot button {
  color: var(--accent-dark); background: transparent; border: none; padding: 5px 0; font-weight: 600; gap: 4px; flex: none;
  &::after { content: ''; position: absolute; inset: 0; z-index: 1; border-radius: 12px; }
  &:disabled { color: var(--muted); cursor: default; }
}
</style>

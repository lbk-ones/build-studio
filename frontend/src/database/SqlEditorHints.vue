<script setup lang="ts">
import { computed } from 'vue'
import { Keyboard } from 'lucide-vue-next'
import { mod, alt } from './sqlShortcuts'

const props = defineProps<{ connected: boolean, expand: boolean, native?: boolean }>()
const shortcuts = computed(() => [
  ...(props.connected ? [
    { label: props.native ? '运行命令或选区' : '运行当前语句或选区', keys: [mod, 'Enter'] },
    ...(!props.native ? [{ label: '运行整个脚本', keys: [mod, 'Shift', 'Enter'] },
      { label: '侧栏预览表结构', keys: [mod, 'Shift', 'O'] }] : []),
    { label: '查找工作区标签', keys: [mod, 'P'] },
  ] : []),
  { label: '代码补全', keys: ['Ctrl', '空格'], alternative: [alt, '/'] },
  { label: '填写下一个模板参数', keys: ['Tab'] },
  ...(!props.native ? [{ label: '格式化选区或脚本', keys: [mod, 'Shift', 'F'] }] : []),
  { label: '保存脚本', keys: [mod, 'S'] },
  { label: '查找与替换', keys: [mod, 'F'] },
  { label: '在下方插入新行', keys: ['Shift', 'Enter'] },
  ...(props.expand && !props.native ? [{ label: '在 * 旁展开字段', keys: [alt, 'Enter'] }] : []),
  ...(!props.native ? [{ label: props.connected ? '查看结构或跳转到定义' : '跳转到定义或同名处', keys: [mod, '单击名称'] }] : []),
  { label: '调整编辑器字号', keys: [mod, '滚轮'] },
])
</script>

<template>
  <aside class="sql-hints" :aria-label="native ? '命令编辑器快捷键' : 'SQL 编辑器快捷键'">
    <div class="guide">
      <div class="caption"><Keyboard :size="15" />常用快捷键</div>
      <div class="shortcuts">
        <div v-for="item in shortcuts" :key="item.label" class="shortcut">
          <span>{{ item.label }}</span>
          <span class="combination">
            <template v-for="(key, index) in item.keys" :key="key"><i v-if="index">+</i><kbd>{{ key }}</kbd></template>
            <span v-if="item.alternative" class="alternative">
              或 <kbd>{{ item.alternative[0] }}</kbd><i>+</i><kbd>{{ item.alternative[1] }}</kbd>
            </span>
          </span>
        </div>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.sql-hints {
  position: absolute; inset: calc(16px + 1.72 * var(--sql-font-size)) 16px 8px calc(35px + 1.7 * var(--sql-font-size));
  z-index: 1; pointer-events: none; user-select: none; overflow: hidden; container: sql-help / size;
  display: grid; place-items: center; color: #68738c; font-size: 12px; line-height: 1.4;
}
.guide { width: min(100%, 608px); height: min(100%, 182px); display: flex; flex-direction: column; }
.caption { display: flex; align-items: center; gap: 6px; color: #555f7b; font-weight: 600; margin-bottom: 6px; }
.caption svg { color: var(--accent); }
.caption::after { content: ''; flex: 1; height: 1px; background: #edf0f6; margin-left: 4px; }
/* Fit only whole rows. Narrow panes keep the highest-priority actions first. */
.shortcuts {
  flex: 1; min-height: 0; display: grid; grid-template-columns: repeat(2, minmax(0, 1fr));
  grid-template-rows: repeat(auto-fit, minmax(25px, 1fr)); grid-auto-rows: 0;
  column-gap: clamp(22px, 6cqw, 48px); align-content: center;
}
.shortcut, .combination, .alternative { display: flex; align-items: center; white-space: nowrap; }
.shortcut { gap: 6px; justify-content: space-between; overflow: hidden; }
.combination, .alternative { gap: 3px; font-size: 11px; color: #8490aa; }
.alternative { margin-left: 2px; }
i { font-style: normal; }
kbd {
  padding: 0 5px; min-width: 18px; text-align: center;
  border: 1px solid #dce1ee; border-bottom-color: #c8cfe0; border-radius: 4px;
  background: #f7f8fc; color: #586483; font: 500 11px/17px Inter, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif;
}
@container sql-help (width < 520px) {
  .guide { width: min(100%, 324px); height: min(100%, 320px); }
  .shortcuts { grid-template-columns: minmax(0, 1fr); }
}
@container sql-help (height < 150px) or ((width < 520px) and (height < 225px)) {
  .caption { display: none; }
}
@container sql-help (height < 52px) {
  .shortcuts { grid-template-rows: repeat(auto-fit, minmax(21px, 1fr)); }
}
@container sql-help (width < 243px) {
  .alternative { display: none; }
  .shortcut { font-size: 11px; gap: 4px; }
  .combination { gap: 2px; }
  kbd { padding-inline: 2px; }
}
@container sql-help (width < 194px) or (height < 21px) {
  .guide { display: none; }
}
</style>

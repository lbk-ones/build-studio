<script setup lang="ts">
import { defineAsyncComponent, ref } from 'vue'
import { Copy } from 'lucide-vue-next'
import { copyText, errorText, useStudio } from '../studio'

const GlobalVariables = defineAsyncComponent(() => import('../components/GlobalVariables.vue'))
const store = useStudio()
const problem = ref('')
const references = [
  { syntax: '${global.uuid}', detail: '本次预览生成的 UUID v4 字符串' },
  { syntax: '${global.snowKey}', detail: '本次预览生成的雪花算法 ID（十进制字符串）' },
  { syntax: '${current.date}', detail: '运行预览时的本机时间，格式为 yyyyMMddHHmmss，例如 20261127143005' },
  { syntax: '${project.name}', detail: '项目名称' },
  { syntax: '${project.dir}', detail: '项目工作目录的绝对路径' },
  { syntax: '${project.tag}', detail: '本次运行所用的环境标签，例如 开发(dev)' },
  { syntax: '${runtime.artifactDir}', detail: '执行记录的制品根目录绝对路径。关联工作流使用来源构建的目录。' },
  { syntax: '${runtime.artifactId}', detail: '制品根目录的最后一级名称。关联工作流使用来源构建的执行记录 ID。' },
  { syntax: '${git.branch}', detail: '当前 Git 分支' },
  { syntax: '${git.commit}', detail: '当前 Git 提交的完整哈希' },
  { syntax: '${git.shortCommit}', detail: '当前 Git 提交哈希的前 8 位' },
  { syntax: '${git.tag}', detail: '指向当前提交的 Git 标签。多个标签按名称排序取首个，没有标签时为空。' },
  { syntax: '${git.log}', detail: '最近一次 Git 提交的摘要，格式为【短哈希】提交时间   提交人  提交信息' },
  { syntax: '${params.version}', detail: '名为 version 的自定义参数。可将 version 换成已定义的参数名。' },
]
const parameterExample = '# 使用构建时间作为版本号\nversion=${current.date}\nartifact=app-${params.version}.zip'
const examples = [
  { field: '本地命令 · 参数', input: '--version=${params.version}', output: '--version=20261127143005' },
  { field: '制品归档 · 归档匹配规则', input: 'dist/${params.artifact}', output: 'dist/app-20261127143005.zip' },
  { field: '桌面通知 · 通知正文', input: '${project.name} -${project.tag} 构建成功', output: '示例项目 -开发(dev) 构建成功' },
]

async function copy(value: string) {
  problem.value = ''
  try {
    await copyText(value)
    store.tell('已复制到剪贴板')
  } catch (reason) {
    problem.value = errorText(reason)
  }
}
</script>

<template>
  <div class="page">
    <header class="page-heading">
      <div><h1>参数和变量</h1><p>查阅流水线参数语法，管理可在构建预览中引用的全局变量。</p></div>
    </header>
    <div v-if="problem" class="inline-error" role="alert">{{ problem }}</div>
    <el-tabs>
      <el-tab-pane label="参数">
        <div class="parameter-reference">
          <section class="collection" aria-labelledby="reference-heading">
            <h2 id="reference-heading">变量参照</h2>
            <div class="card">
              <el-table :data="references" row-key="syntax" class="studio-table">
                <el-table-column label="引用语法" min-width="182">
                  <template #default="{ row }"><code>{{ row.syntax }}</code></template>
                </el-table-column>
                <el-table-column prop="detail" label="取值" min-width="250" />
                <el-table-column width="76" label="操作">
                  <template #default="{ row }">
                    <el-button text class="icon-button" :title="'复制 ' + row.syntax" :aria-label="'复制 ' + row.syntax" @click="copy(row.syntax)"><Copy :size="16" /></el-button>
                  </template>
                </el-table-column>
              </el-table>
            </div>
          </section>
          <section class="collection" aria-labelledby="usage-heading">
            <h2 id="usage-heading">在哪里填写参数</h2>
            <div class="card parameter-usage">
              <dl>
                <dt>流水线编辑 · 默认参数</dt><dd>为使用该流水线的项目提供默认值。</dd>
                <dt>项目配置 · 参数覆盖</dt><dd>为当前项目设置专用值，覆盖流水线的同名默认值。</dd>
                <dt>构建预览 · 运行参数</dt><dd>为这一次运行设置值，优先使用这里填写的同名参数。</dd>
              </dl>
              <p>每行填写一项 <code>名称=值</code>。例如 <code>version=1.0.0</code> 在步骤字段中用 <code>${params.version}</code> 引用。参数值也可以引用全局变量或其他参数。自定义变量使用 <code>${vars.名称}</code> 引用。</p>
              <p>以 <code>#</code> 开头的整行会作为注释跳过，参数值中的 <code>#</code> 会原样保留。</p>
              <div class="row-actions example-heading"><strong>运行参数示例</strong><el-button text type="primary" @click="copy(parameterExample)"><Copy :size="14" />复制示例</el-button></div>
              <pre><code>{{ parameterExample }}</code></pre>
            </div>
          </section>
          <section class="collection" aria-labelledby="steps-heading">
            <h2 id="steps-heading">在流水线步骤中引用</h2>
            <div class="card">
              <el-table :data="examples" row-key="field" class="studio-table">
                <el-table-column prop="field" label="填写位置" min-width="170" />
                <el-table-column label="填写内容" min-width="225">
                  <template #default="{ row }"><code>{{ row.input }}</code></template>
                </el-table-column>
                <el-table-column label="展开结果示例" min-width="210">
                  <template #default="{ row }"><code>{{ row.output }}</code></template>
                </el-table-column>
              </el-table>
            </div>
            <div class="card parameter-usage">
              <p>本地命令的可执行程序、命令和脚本的参数、脚本文件路径、归档匹配规则，以及交付步骤的配置字段都可使用变量。</p>
              <p>阶段名和步骤名是固定文本。内联脚本按原文执行，需要变量时可在步骤的「参数」里逐行传入，再用脚本的参数读取方式获取。</p>
              <p>修改运行参数后，点击「重新预览」，在步骤清单中核对命令、参数和归档规则。运行参数输入框会保留填写时的表达式。引用不存在的变量或形成循环引用时，预览会提示错误。</p>
            </div>
          </section>
        </div>
      </el-tab-pane>
      <el-tab-pane label="变量" lazy>
        <GlobalVariables @copy="copy" />
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<style scoped>
.parameter-reference { display: grid; gap: 20px; }
.parameter-usage { display: grid; gap: 10px; padding: 16px 21px; font-size: 13px; line-height: 1.6; }
.parameter-usage dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 6px 16px; margin: 0; }
.parameter-usage dt { font-weight: 650; }
.parameter-usage dd { margin: 0; color: var(--muted); }
.parameter-usage pre { margin: 0; padding: 10px 12px; border-radius: 6px; overflow: auto; background: var(--canvas); }
.example-heading { justify-content: space-between; }
</style>

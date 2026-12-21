import { createRouter, createWebHashHistory, type Router } from 'vue-router'
import Dashboard from './views/Dashboard.vue'

const Projects = () => import('./views/Projects.vue')
const Pipelines = () => import('./views/Pipelines.vue')
const Parameters = () => import('./views/Parameters.vue')
const Executions = () => import('./views/Executions.vue')
const Artifacts = () => import('./views/Artifacts.vue')
const Library = () => import('./views/Library.vue')
const Toolchain = () => import('./views/Toolchain.vue')
const Credentials = () => import('./views/Credentials.vue')
const Agents = () => import('./views/Agents.vue')
const AgentMonitor = () => import('./views/AgentMonitor.vue')
const AgentShell = () => import('./views/AgentShell.vue')
const AgentDatabase = () => import('./views/AgentDatabase.vue')
const SshShell = () => import('./views/SshShell.vue')

export function returnToPath(router: Router, path: string) {
  const previous = router.options.history.state.back
  if (typeof previous === 'string' && router.resolve(previous).path === path) {
    router.back()
  } else {
    void router.push(path)
  }
}

export default createRouter({
  history: createWebHashHistory(),
  routes: [
    { path: '/', component: Dashboard, meta: { title: '工作台' } },
    { path: '/projects', component: Projects, meta: { title: '项目管理' } },
    { path: '/pipelines', component: Pipelines, meta: { title: '流水线' } },
    { path: '/parameters', component: Parameters, meta: { title: '参数和变量' } },
    { path: '/components', component: Library, props: { section: 'components' }, meta: { title: '组件库' } },
    { path: '/tools', component: Toolchain, meta: { title: '工具链' } },
    { path: '/agents', component: Agents, meta: { title: '远程 Agent' } },
    { path: '/agent-monitor', component: AgentMonitor, meta: { title: '主机监控' } },
    { path: '/agent-shell', component: AgentShell, meta: { title: 'Agent Shell' } },
    { path: '/agent-database', component: AgentDatabase, meta: { title: 'Agent 数据库' } },
    { path: '/database', component: AgentDatabase, props: { local: true }, meta: { title: '本地数据库' } },
    { path: '/ssh-shell', component: SshShell, meta: { title: 'SSH 终端' } },
    { path: '/credentials', component: Credentials, meta: { title: '凭证管理' } },
    { path: '/executions/:id?', component: Executions, meta: { title: '执行中心' } },
    { path: '/artifacts', component: Artifacts, meta: { title: '制品管理' } },
    { path: '/settings', component: Library, props: { section: 'settings' }, meta: { title: '设置' } },
  ],
})

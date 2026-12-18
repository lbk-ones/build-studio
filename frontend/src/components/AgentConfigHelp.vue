<template>
  <dl class="agent-config-fields" aria-label="Agent 配置参数说明">
    <dt><code>listen</code></dt>
    <dd>Agent 的监听地址。添加节点时填 Agent 的实际 IP 和端口。</dd>
    <dt><code>agentId</code> / <code>password</code></dt>
    <dd>节点 ID 和连接口令，必须与控制端登记的值一致。</dd>
    <dt><code>workDir</code></dt>
    <dd>任务工作目录，留空使用数据目录下的 <code>workspaces</code>。</dd>
    <dt><code>maxConcurrency</code></dt>
    <dd>所有控制端共用的构建并发上限，模板值为 10。</dd>
    <dt><code>authorizedDirectories</code></dt>
    <dd>允许任务复制的目录，键为别名，值为 Agent 上的绝对路径。</dd>
    <dt><code>redactEnv</code></dt>
    <dd>需要在日志中隐藏其值的环境变量名。</dd>
    <dt><code>systemTools</code></dt>
    <dd>要从 Agent 的 <code>PATH</code> 额外检测的命令名。</dd>
    <dt><code>tlsCertFile</code> / <code>tlsKeyFile</code></dt>
    <dd>服务器上的证书和私钥路径。手动部署建议用绝对路径，SSH 部署相对于 Agent 工作目录。两项都填写时启用 HTTPS。</dd>
    <dt><code>shell.enabled</code></dt>
    <dd>Agent Shell 总开关，默认关闭。启用时需配置 HTTPS。</dd>
    <dt><code>shell.allowlistEnabled</code></dt>
    <dd>默认关闭，使用同一主机的 SSH 凭证登录。开启后只运行 <code>shell.allowlist</code> 中的命令，空名单禁止执行。</dd>
  </dl>
  <p class="agent-controllers-hint">
    <strong><code>controllers</code>（额外控制端）</strong><br />
    控制端就是连接 Agent 的 Build Studio 桌面端。只有一个桌面端时保留 <code>{}</code>。
    多个桌面端共用时，把其他桌面端生成的凭据填在这里，键填 <code>agentId</code>，值填 <code>password</code>。ID 和口令各自都不能重复。
  </p>
</template>

<style scoped>
.agent-config-fields { display: grid; grid-template-columns: min(32%, 200px) minmax(0, 1fr); gap: 10px 16px; margin: 0; font-size: 13px; line-height: 1.55; overflow-wrap: anywhere; }
.agent-config-fields dt { font-weight: 600; }
.agent-config-fields dd { margin: 0; color: var(--ep-text-color-secondary); }
.agent-controllers-hint { margin: 0; padding-top: 10px; border-top: 1px solid var(--ep-border-color); font-size: 13px; line-height: 1.5; }
</style>

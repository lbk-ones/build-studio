<script setup lang="ts">
import { defaultDatabaseConnections } from '../database/connectionPool'
</script>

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
    <dd>必填。服务器证书和私钥路径，手动部署建议用绝对路径，SSH 部署相对于 Agent 工作目录。仅支持 HTTPS 和 WSS。</dd>
    <dt><code>controllerCertificates</code></dt>
    <dd>每个已启用身份绑定一张客户端公钥证书，包括顶层 agentId。控制端在线时会在到期前 30 天内自动续期，私钥仅在各控制端本机加密保存。</dd>
    <dt><code>pendingControllerIds</code></dt>
    <dd>旧节点升级时自动生成。待登记的控制端不能仅凭口令连接，可通过一键更新在线登记本机证书，无需重启。</dd>
    <dt><code>database.enabled</code></dt>
    <dd>通过 Agent 中转数据库操作。默认关闭，开启后需要 HTTPS。使用 JDBC 时需要 JDK 17+，可用 <code>database.java</code> 指定 Java 可执行文件的绝对路径。</dd>
    <dt><code>database.allowedHosts</code></dt>
    <dd>限定目标，例如 <code>["db.lan:3306","127.0.0.1:5432"]</code>，空列表允许所有可达目标。<code>readOnly</code> 用于防误操作，还应使用数据库只读账号。</dd>
    <dt><code>database.fileAccess</code></dt>
    <dd>允许 H2、SQLite 和 DuckDB，包括内存库。仅限可信控制端。</dd>
    <dt><code>database.maxSessions</code> / <code>database.idleMinutes</code></dt>
    <dd>所有控制端默认共用 {{ defaultDatabaseConnections }} 个物理连接名额。名额不足时按需释放可恢复的空闲连接。工作区默认空闲 30 分钟后断开。</dd>
    <dt><code>shell.enabled</code></dt>
    <dd>一键部署默认开启，手动部署默认关闭。配置 HTTPS 并启用后，可通过加密 WebSocket 打开原生终端和文件管理。终端使用 Agent 运行账户的权限。</dd>
    <dt><code>shell.directory</code></dt>
    <dd>可选的服务器绝对路径，指定终端和文件面板的初始目录。留空时为每个控制端分配独立的持久目录。终端与文件面板均可访问 Agent 运行账户有权限的其他目录。</dd>
    <dt><code>shell.allowlistEnabled</code></dt>
    <dd>设为 <code>true</code> 时仅允许执行 <code>shell.allowlist</code> 中的命令，空名单禁止执行，同时关闭交互终端和文件管理。升级时若要保留限制，请明确设为 <code>true</code>。</dd>
  </dl>
  <p class="agent-controllers-hint">
    <strong><code>controllers</code>（额外控制端）</strong><br />
    控制端就是连接 Agent 的 Build Studio 桌面端。只有一个桌面端时保留 <code>{}</code>。
    多个桌面端共用时，把其他桌面端生成的凭据填在这里，键填 <code>agentId</code>，值填 <code>password</code>。同时将各自的证书条目合并到 <code>controllerCertificates</code>。ID、密钥和口令不能重复。
  </p>
</template>

<style scoped>
.agent-config-fields { display: grid; grid-template-columns: min(32%, 200px) minmax(0, 1fr); gap: 10px 16px; margin: 0; font-size: 13px; line-height: 1.55; overflow-wrap: anywhere; }
.agent-config-fields dt { font-weight: 600; }
.agent-config-fields dd { margin: 0; color: var(--ep-text-color-secondary); }
.agent-controllers-hint { margin: 0; padding-top: 10px; border-top: 1px solid var(--ep-border-color); font-size: 13px; line-height: 1.5; }
</style>

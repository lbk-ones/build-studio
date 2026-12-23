package studio

const agentSchema = `
CREATE TABLE IF NOT EXISTS agent_node (
	id TEXT PRIMARY KEY,
	record TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_connection (
	agent_id TEXT PRIMARY KEY REFERENCES agent_node(id) ON DELETE CASCADE,
	secret TEXT NOT NULL
);
-- 创建模板时还没有登记节点，客户端身份需要先于 agent_node 保存。
CREATE TABLE IF NOT EXISTS agent_controller_identity (
	agent_id TEXT PRIMARY KEY,
	certificate TEXT NOT NULL,
	secret TEXT NOT NULL
);
-- 先保存待确认的续期公钥证书，响应丢失时可用原私钥再次验证。
CREATE TABLE IF NOT EXISTS agent_controller_renewal (
	agent_id TEXT PRIMARY KEY REFERENCES agent_controller_identity(agent_id) ON DELETE CASCADE,
	certificate TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_database_profile (
	id TEXT PRIMARY KEY,
	agent_id TEXT REFERENCES agent_node(id),
	record TEXT NOT NULL,
	secret TEXT NOT NULL,
	notes TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS database_profiles_by_node ON agent_database_profile(agent_id);
CREATE TABLE IF NOT EXISTS database_script (
	id TEXT PRIMARY KEY,
	profile_id TEXT NOT NULL REFERENCES agent_database_profile(id) ON DELETE CASCADE,
	name TEXT NOT NULL COLLATE NOCASE,
	scope TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	sidebar_at INTEGER NOT NULL,
	revision TEXT NOT NULL,
	secret TEXT NOT NULL,
	UNIQUE(profile_id,name)
);
CREATE TABLE IF NOT EXISTS agent_remote_task (
	task_id TEXT PRIMARY KEY REFERENCES execution(id),
	agent_id TEXT NOT NULL REFERENCES agent_node(id),
	attempt INTEGER NOT NULL,
	event_seq INTEGER NOT NULL DEFAULT 0,
	log_bytes INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS agent_remote_task_node ON agent_remote_task(agent_id);
CREATE TABLE IF NOT EXISTS agent_command (
	id TEXT PRIMARY KEY,
	agent_id TEXT NOT NULL REFERENCES agent_node(id),
	task_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	payload TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'PENDING',
	sent_at INTEGER NOT NULL DEFAULT 0,
	result TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	history_hidden INTEGER NOT NULL DEFAULT 0,
	progress TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS agent_command_pending ON agent_command(agent_id, status, sent_at);
CREATE TABLE IF NOT EXISTS agent_transfer (
	id TEXT PRIMARY KEY,
	agent_id TEXT NOT NULL REFERENCES agent_node(id),
	task_id TEXT NOT NULL,
	direction TEXT NOT NULL,
	step_id TEXT NOT NULL DEFAULT '',
	relative_path TEXT NOT NULL DEFAULT '',
	file_name TEXT NOT NULL,
	size INTEGER NOT NULL,
	digest TEXT NOT NULL,
	token_hash TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	status TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_artifact_transfer ON agent_transfer(task_id, step_id, relative_path) WHERE direction = 'upload';
PRAGMA user_version = 15;
`

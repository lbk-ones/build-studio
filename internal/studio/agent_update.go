package studio

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"
	"time"

	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type AgentUpdateRequest struct {
	NodeID               string `json:"nodeId"`
	Address              string `json:"address"`
	CredentialID         string `json:"credentialId"`
	Revision             string `json:"revision"`
	ConfirmedFingerprint string `json:"confirmedFingerprint"`
	ExpectedVersion      string `json:"expectedVersion"`
}

type AgentUpdateResult struct {
	Fingerprint string `json:"fingerprint"`
	Version     string `json:"version"`
	Warning     string `json:"warning"`
}

func (g *agentConnections) isUpdating(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return id != "" && g.updating == id
}

func (s *Studio) updateNode(id string) (AgentNode, error) {
	node, err := readJSON[AgentNode](s.db.Model("agent_node").Where("id", id), "record")
	if err != nil || node.Management != agentEnabled || node.Address == "" {
		return AgentNode{}, errors.New("请先启用节点并配置 Agent 地址")
	}
	return node, nil
}

// SSH 更新独立于 Agent Shell，旧节点也可以选择同一主机的凭证。
func (s *Studio) AgentUpdateCredentials(id string) ([]Credential, error) {
	node, err := s.updateNode(id)
	if err != nil {
		return nil, err
	}
	host, err := AgentCertificateHost(node.Address)
	if err != nil {
		return nil, err
	}
	return s.matchingSSHCredentials(&agentSSHScope{host: host})
}

func (s *Studio) checkAgentIdle(node AgentNode, expected, bundled string) error {
	current, err := s.updateNode(node.ID)
	if err != nil || current.Address != node.Address {
		return errors.New("节点信息已改变，请刷新后重试")
	}
	if expected != "" {
		if current.Version != expected {
			return errors.New("节点版本已改变，请刷新后重新选择")
		}
		switch agentVersionStatus(current, bundled) {
		case "available", "current":
		default:
			return errors.New("无法确认此节点可安全批量更新，已跳过")
		}
	}
	count, err := s.db.Model("agent_remote_task t").InnerJoin("execution e", "e.id=t.task_id").Where("t.agent_id", node.ID).
		WhereIn("e.status", []string{Queued, Preparing, Running, Cancelling}).Count()
	if err != nil {
		return err
	}
	if count > 0 || current.Health.RunningTasks > 0 && s.agents.online(node.ID) {
		return errors.New("节点有未结束的构建任务，请稍后再更新")
	}
	count, err = s.db.Model("agent_command").Where("agent_id", node.ID).
		WhereIn("kind", []string{p.ToolInstall, p.ToolUpdate, p.ToolRemove}).
		WhereIn("status", []string{"PENDING", "SENT", "ACKNOWLEDGED"}).Count()
	if err != nil {
		return err
	}
	if count > 0 {
		return errors.New("节点有未完成的工具链操作，请稍后再更新")
	}
	return nil
}

// UpdateAgent 只从已登记节点推导目标主机和安装目录，不接受远程命令或本地文件路径。
func (s *Studio) UpdateAgent(ctx context.Context, req AgentUpdateRequest, programs fs.FS, report func(string)) (AgentUpdateResult, error) {
	var result AgentUpdateResult
	ctx, done, err := s.beginAgentDeployment(ctx)
	if err != nil {
		return result, err
	}
	defer done()
	node, err := s.updateNode(req.NodeID)
	if err != nil {
		return result, err
	}
	if req.Address != node.Address {
		return result, errors.New("节点地址已改变，请刷新后重试")
	}
	host, err := AgentCertificateHost(node.Address)
	if err != nil {
		return result, err
	}
	endpoint, err := url.Parse(node.Address)
	if err != nil {
		return result, err
	}
	port := endpoint.Port()
	if port == "" {
		port = "443"
		if endpoint.Scheme == "http" {
			port = "80"
		}
	}
	bundled := bundledAgentVersion(programs)
	if err := s.checkAgentIdle(node, req.ExpectedVersion, bundled); err != nil {
		return result, err
	}
	report("验证 SSH 主机并登录")
	conn, pin, err := s.agentDeploySSH(ctx, host, req.CredentialID, req.Revision, req.ConfirmedFingerprint)
	if err != nil || pin != "" {
		return AgentUpdateResult{Fingerprint: pin}, err
	}
	defer conn.Close()
	report("核对 Linux 架构、安装目录与节点 ID")
	target, err := inspectDeployHost(conn, port, true)
	if err != nil {
		return result, err
	}
	program, err := target.program(programs)
	if err != nil {
		return result, err
	}
	files, err := sftp.NewClient(conn)
	if err != nil {
		return result, fmt.Errorf("打开 SFTP 失败：%w", err)
	}
	defer files.Close()
	if err := target.checkInstallation(conn, files, node.ID); err != nil {
		return result, err
	}
	if req.ExpectedVersion != "" {
		report("核对服务器上的 Agent 版本")
		if err := target.checkInstalledVersion(conn, req.ExpectedVersion); err != nil {
			return result, err
		}
	}
	stage := path.Join(target.dir, updateDir)
	if err := files.Mkdir(stage); err != nil {
		return result, fmt.Errorf("无法新建 %s，请检查是否已有更新任务或未处理的备份：%w", stage, err)
	}
	// 暂存目录同时充当远端互斥锁。替换结果不确定时保留备份以供恢复。
	keep := false
	defer func() {
		if keep {
			return
		}
		for _, name := range []string{"next", "previous", "candidate"} {
			_ = files.Remove(path.Join(stage, name))
		}
		_ = files.RemoveDirectory(stage)
	}()
	if err := files.Chmod(stage, 0700); err != nil {
		return result, err
	}
	report("上传新版 Agent 程序")
	next := deployFile{"next", program, 0700}
	if err := next.upload(files, path.Join(stage, "next")); err != nil {
		return result, fmt.Errorf("上传 Agent 失败：%w", err)
	}
	report("校验程序 SHA-256")
	if err := verifyDeployFiles(conn, stage, fmt.Sprintf("%x  next\n", sha256.Sum256(program))); err != nil {
		return result, err
	}

	g := s.agents
	g.mu.Lock()
	if session := g.sessions[node.ID]; session != nil && session.shell != nil && session.shell.update.State == p.Running && time.Now().Before(session.shell.expires) {
		g.mu.Unlock()
		return result, errors.New("请等待节点的 Shell 命令结束后再更新")
	}
	g.updating = node.ID
	g.mu.Unlock()
	defer func() { g.mu.Lock(); g.updating = ""; g.mu.Unlock() }()
	if err := s.checkAgentIdle(node, req.ExpectedVersion, bundled); err != nil {
		return result, err
	}
	if deadline, _ := ctx.Deadline(); time.Until(deadline) < 50*time.Second {
		return result, errors.New("上传耗时过长，未替换程序，请检查网络后重试")
	}
	report("备份旧程序并原子替换")
	exe := path.Join(target.dir, "buildstudio-agent")
	previous := path.Join(stage, "previous")
	if err := files.Link(exe, previous); err != nil {
		return result, fmt.Errorf("无法备份旧程序，请检查 SFTP 硬链接支持：%w", err)
	}
	// 后台进程模式按可执行文件的 inode 定位进程，回退时也要保留新程序的引用。
	if target.service == "" {
		if err := files.Link(path.Join(stage, "next"), path.Join(stage, "candidate")); err != nil {
			return result, err
		}
	}
	keep = true
	if err := files.PosixRename(path.Join(stage, "next"), exe); err != nil {
		if _, ok := errors.AsType[*sftp.StatusError](err); ok {
			keep = false
			return result, fmt.Errorf("SFTP 原子替换失败：%w", err)
		}
		return result, fmt.Errorf("无法确认替换结果，请检查 %s 和备份 %s：%w", exe, previous, err)
	}
	restart := func(old string) error {
		if err := target.restart(conn, old); err != nil {
			return fmt.Errorf("重启失败：%w", err)
		}
		// 丢弃旧的 WebSocket，只有新握手和 Ping 均成功才算更新完成。
		g.reload(node.ID)
		report("重新连接并测试 Agent")
		if err := s.waitAgent(ctx, node.ID); err != nil {
			return err
		}
		if old == "previous" && req.ExpectedVersion != "" {
			current, err := s.updateNode(node.ID)
			if err != nil {
				return err
			}
			if current.Version != bundled {
				return errors.New("重启后节点上报的版本与内置版本不一致")
			}
		}
		return nil
	}
	report("按原启动方式重启 Agent")
	if err := restart("previous"); err != nil {
		report("更新未通过，正在恢复旧程序")
		if restoreErr := files.PosixRename(previous, exe); restoreErr != nil {
			return result, fmt.Errorf("更新失败（%v），自动回退失败，请检查备份 %s：%w", err, previous, restoreErr)
		}
		keep = false
		if restartErr := restart("candidate"); restartErr != nil {
			return result, fmt.Errorf("更新失败（%v），已还原旧程序，但未能确认旧版可用：%w", err, restartErr)
		}
		return result, fmt.Errorf("更新失败，已恢复旧程序并通过连接测试：%w", err)
	}
	keep = false
	err = s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		current, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", node.ID), "record")
		if err != nil {
			return err
		}
		if current.Management != agentEnabled || current.Address != node.Address {
			return errors.New("节点已改变")
		}
		result.Version = current.Version
		if current.SSHCredentialID == req.CredentialID {
			return nil
		}
		current.SSHCredentialID = req.CredentialID
		return writeAgentNode(tx, current)
	})
	if err != nil {
		result.Warning = "更新已完成，但未能记住 SSH 凭证：" + err.Error()
	}
	s.changed()
	return result, nil
}

const updateDir = ".buildstudio-update"

// 离线节点的上报记录可能已过时。只用已校验的安装路径拼接命令，
// 在本地比较版本，不把远端上报或前端传入的字符串拼入 Shell。
func (target deployHost) checkInstalledVersion(conn *ssh.Client, expected string) error {
	session, err := conn.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	output, err := session.Output("cd " + target.dir + " && ./buildstudio-agent --version")
	if err != nil || strings.TrimSpace(string(output)) != expected {
		return errors.New("无法确认服务器上的 Agent 版本与节点上报一致，已跳过，请检查后刷新")
	}
	return nil
}

// 只读取配置中的身份字段，不将内容返回给界面或写回服务器。
func (target *deployHost) checkInstallation(conn *ssh.Client, files *sftp.Client, id string) error {
	info, err := files.Lstat(target.dir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("未找到一键部署目录 %s，请检查 SSH 账户和 Agent 端口", target.dir)
	}
	for _, name := range []string{"buildstudio-agent", "agent.json"} {
		info, err := files.Lstat(path.Join(target.dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("安装目录缺少常规文件 %s，已停止更新", name)
		}
	}
	config, err := files.Open(path.Join(target.dir, "agent.json"))
	if err != nil {
		return errors.New("无法读取远端 agent.json")
	}
	defer config.Close()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(config, limit+1))
	defer clear(data)
	var identity struct {
		AgentID string `json:"agentId"`
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &identity) != nil || identity.AgentID != id {
		return errors.New("远端 agent.json 无效或节点 ID 不匹配，未替换程序")
	}
	unit, err := files.Lstat(path.Join(target.dir, target.service))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		target.service = ""
	case err != nil || !unit.Mode().IsRegular():
		return errors.New("无法确认原 systemd 服务文件，已停止更新")
	}
	return target.checkRestart(conn)
}

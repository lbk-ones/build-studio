package studio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type AgentUpdateRequest struct {
	EnrollOnly           bool   `json:"enrollOnly,omitempty"`
	NodeID               string `json:"nodeId"`
	Address              string `json:"address"`
	CredentialID         string `json:"credentialId"`
	Revision             string `json:"revision"`
	ConfirmedFingerprint string `json:"confirmedFingerprint"`
	ExpectedVersion      string `json:"expectedVersion"`
}

type AgentUpdateResult struct {
	EnrollmentOnly bool   `json:"enrollmentOnly,omitempty"`
	Fingerprint    string `json:"fingerprint"`
	Version        string `json:"version"`
	Warning        string `json:"warning"`
}

func (g *agentConnections) isUpdating(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return id != "" && g.updating == id
}

// 调用方持有部署任务槽。维护期间不再向此节点派发命令或打开新终端。
func (s *Studio) reserveMaintenance(id string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.agents
	g.mu.Lock()
	defer g.mu.Unlock()
	if session := g.sessions[id]; session != nil && session.databaseBusy() {
		return nil, errors.New("请先断开该节点的数据库连接并等待驱动下载结束")
	}
	if session := g.sessions[id]; session != nil && (len(session.terminals) > 0 || session.shell != nil && session.shell.update.State == p.Running && time.Now().Before(session.shell.expires)) {
		return nil, errors.New("请先关闭该节点的原生会话并等待 Shell 命令结束")
	}
	g.updating = id
	return func() { g.mu.Lock(); g.updating = ""; g.mu.Unlock() }, nil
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
	return s.checkAgentWork(current)
}

func (s *Studio) checkAgentWork(current AgentNode) error {
	// 本机正在准备上传的构建可能还没有 agent_remote_task 记录。
	count, err := s.db.Model("execution e").LeftJoin("agent_remote_task t", "e.id=t.task_id").
		Where("COALESCE(t.agent_id, json_extract(e.record, '$.agentId')) = ?", current.ID).
		WhereIn("e.status", []string{Queued, Preparing, Running, Cancelling}).Count()
	if err != nil {
		return err
	}
	if count > 0 || current.Health.RunningTasks > 0 && s.agents.online(current.ID) {
		return errors.New("节点有未结束的构建任务，请稍后再试")
	}
	count, err = s.db.Model("agent_command").Where("agent_id", current.ID).
		WhereIn("kind", []string{p.ToolInstall, p.ToolUpdate, p.ToolRemove}).
		WhereIn("status", []string{"PENDING", "SENT", "ACKNOWLEDGED"}).Count()
	if err != nil {
		return err
	}
	if count > 0 {
		return errors.New("节点有未完成的工具链操作，请稍后再试")
	}
	return nil
}

// UpdateAgent 只从已登记节点推导目标主机和安装目录，不接受远程命令或本地文件路径。
func (s *Studio) UpdateAgent(ctx context.Context, req AgentUpdateRequest, programs fs.FS, report func(string)) (AgentUpdateResult, error) {
	return s.maintainAgent(ctx, req, programs, false, report)
}

// RestartAgent 仅通过原部署账户重启现有程序，不依赖桌面端是否打包了 Linux Agent。
func (s *Studio) RestartAgent(ctx context.Context, req AgentUpdateRequest, report func(string)) (AgentUpdateResult, error) {
	if req.ExpectedVersion != "" || req.EnrollOnly {
		return AgentUpdateResult{}, errors.New("重启不接受批量更新版本或登记证书选项")
	}
	return s.maintainAgent(ctx, req, nil, true, report)
}

func (s *Studio) maintainAgent(ctx context.Context, req AgentUpdateRequest, programs fs.FS, restartOnly bool, report func(string)) (AgentUpdateResult, error) {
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
	port := deployPort(node.Address)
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
	files, err := sftp.NewClient(conn)
	if err != nil {
		return result, fmt.Errorf("打开 SFTP 失败：%w", err)
	}
	defer files.Close()
	original, err := target.readInstallation(files)
	if err != nil {
		return result, err
	}
	defer clear(original)
	stage := path.Join(target.dir, updateDir)
	if err := files.Mkdir(stage); err != nil {
		return result, fmt.Errorf("无法新建 %s，请检查是否已有维护任务或未处理的备份：%w", stage, err)
	}
	// 暂存目录同时充当远端互斥锁。替换结果不确定时保留备份以供恢复。
	keep := false
	defer func() {
		if keep {
			return
		}
		if !restartOnly {
			for _, name := range []string{"next", "previous", "candidate", "agent.json.next", "agent.json.previous"} {
				_ = files.Remove(path.Join(stage, name))
			}
		}
		_ = files.RemoveDirectory(stage)
	}()
	if err := files.Chmod(stage, 0700); err != nil {
		return result, err
	}
	if err := target.checkLaunchMethod(conn, files); err != nil {
		return result, err
	}
	config, err := s.prepareAgentConfig(original, node.ID, restartOnly, req.EnrollOnly)
	if err != nil {
		return result, err
	}
	defer clear(config.data)
	enroll := req.EnrollOnly || config.enroll
	// 登记不会中断其他控制端的任务，也不依赖本机的安装包或缓存版本。
	var bundled string
	if !enroll {
		if req.ExpectedVersion != "" && programs != nil {
			bundled = bundledAgentVersion(programs)
		}
		if err := s.checkAgentIdle(node, req.ExpectedVersion, bundled); err != nil {
			return result, err
		}
		if req.ExpectedVersion != "" {
			report("核对服务器上的 Agent 版本")
			if err := target.checkInstalledVersion(conn, req.ExpectedVersion); err != nil {
				return result, err
			}
		}
	}
	configPath := path.Join(target.dir, "agent.json")
	stagedConfig := path.Join(stage, "agent.json.next")
	oldConfig := path.Join(stage, "agent.json.previous")
	var hashes string
	if !restartOnly && !enroll {
		program, err := target.program(programs)
		if err != nil {
			return result, err
		}
		report("上传新版 Agent 程序")
		next := deployFile{"next", program, 0700}
		if err := next.upload(files, path.Join(stage, "next")); err != nil {
			return result, fmt.Errorf("上传 Agent 失败：%w", err)
		}
		hashes = fmt.Sprintf("%x  next\n", sha256.Sum256(program))
	}
	if config.data != nil {
		report("合并本机客户端证书，保留原有 Agent 配置")
		nextConfig := deployFile{"agent.json.next", config.data, 0600}
		if err := nextConfig.upload(files, stagedConfig); err != nil {
			return result, fmt.Errorf("上传临时 agent.json 失败：%w", err)
		}
		hashes += fmt.Sprintf("%x  agent.json.next\n", sha256.Sum256(config.data))
	}
	if hashes != "" {
		report("校验上传文件 SHA-256")
		if err := verifyDeployFiles(conn, stage, hashes); err != nil {
			return result, err
		}
	}

	release, err := s.reserveMaintenance(node.ID)
	if err != nil {
		return result, err
	}
	defer release()
	if enroll {
		if current, err := s.updateNode(node.ID); err != nil || current.Address != node.Address {
			return result, errors.New("节点信息已改变，请刷新后重试")
		}
	} else if err := s.checkAgentIdle(node, req.ExpectedVersion, bundled); err != nil {
		return result, err
	}
	if deadline, _ := ctx.Deadline(); time.Until(deadline) < 50*time.Second {
		return result, errors.New("准备耗时过长，未修改 Agent，请检查网络后重试")
	}
	if restartOnly {
		if err := target.checkConfigUnchanged(files, original); err != nil {
			return result, err
		}
		report("按原启动方式重启 Agent，重新加载配置")
		if err := s.restartAndProbe(ctx, node.ID, target, conn, "", report); err != nil {
			return result, fmt.Errorf("%w，请检查 %s/agent.json 和服务日志", err, target.dir)
		}
		return s.finishAgentMaintenance(ctx, node, req.CredentialID, "重启")
	}
	exe := path.Join(target.dir, "buildstudio-agent")
	previous := path.Join(stage, "previous")
	if !enroll {
		report("备份旧程序和待变更配置")
		if err := files.Link(exe, previous); err != nil {
			return result, fmt.Errorf("无法备份旧程序，请检查 SFTP 硬链接支持：%w", err)
		}
		// 后台进程模式按可执行文件的 inode 定位进程，回退时也要保留新程序的引用。
		if target.service == "" {
			if err := files.Link(path.Join(stage, "next"), path.Join(stage, "candidate")); err != nil {
				return result, err
			}
		}
	}
	if config.data != nil {
		if err := files.Link(configPath, oldConfig); err != nil {
			return result, fmt.Errorf("备份 agent.json 失败，未替换程序：%w", err)
		}
	}
	if err := target.checkConfigUnchanged(files, original); err != nil {
		return result, err
	}
	if config.data != nil {
		keep = true
		if err := files.PosixRename(stagedConfig, configPath); err != nil {
			if _, ok := errors.AsType[*sftp.StatusError](err); ok {
				keep = false
				return result, fmt.Errorf("SFTP 原子替换 agent.json 失败：%w", err)
			}
			return result, fmt.Errorf("无法确认配置替换结果，请检查 %s 和备份 %s：%w", configPath, oldConfig, err)
		}
	}
	restoreConfig := func() error {
		if config.data == nil {
			return nil
		}
		if err := target.checkConfigUnchanged(files, config.data); err != nil {
			return err
		}
		return files.PosixRename(oldConfig, configPath)
	}
	if enroll {
		// 仅刷新本机连接。登记失败也不允许退回到替换程序或重启服务。
		report("在线登记客户端证书并验证双向 TLS，不重启 Agent")
		if config.data != nil || !s.agents.online(node.ID) {
			s.agents.reload(node.ID)
		}
		// 服务始终在线，无需等待进程启动。及时结束失败的探测，为 SSH 回退保留时间。
		if err := s.TestAgent(ctx, node.ID); err != nil {
			if restoreErr := restoreConfig(); restoreErr != nil {
				return result, fmt.Errorf("证书登记验证失败（%v），请检查配置备份 %s：%w", err, oldConfig, restoreErr)
			}
			keep = false
			if config.data != nil {
				s.agents.reload(node.ID)
			}
			return result, fmt.Errorf("证书验证失败，保留原配置，未重启 Agent。请确认当前服务支持在线登记：%w", err)
		}
		keep = false
		return s.finishAgentUpdate(ctx, node, req.CredentialID, config.pending, true)
	}
	keep = true
	if err := files.PosixRename(path.Join(stage, "next"), exe); err != nil {
		if _, ok := errors.AsType[*sftp.StatusError](err); ok {
			if restoreErr := restoreConfig(); restoreErr != nil {
				return result, fmt.Errorf("程序替换失败（%v），请检查配置备份 %s：%w", err, oldConfig, restoreErr)
			}
			keep = false
			return result, fmt.Errorf("SFTP 原子替换失败：%w", err)
		}
		return result, fmt.Errorf("无法确认替换结果，请检查程序与配置及备份目录 %s：%w", stage, err)
	}
	restart := func(old string) error {
		if err := s.restartAndProbe(ctx, node.ID, target, conn, old, report); err != nil {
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
		report("更新未通过，正在恢复旧程序和配置")
		if restoreErr := files.PosixRename(previous, exe); restoreErr != nil {
			return result, fmt.Errorf("更新失败（%v），自动回退失败，请检查备份 %s：%w", err, previous, restoreErr)
		}
		if restoreErr := restoreConfig(); restoreErr != nil {
			return result, fmt.Errorf("更新失败（%v），已还原程序，请检查配置备份 %s：%w", err, oldConfig, restoreErr)
		}
		keep = false
		if restartErr := restart("candidate"); restartErr != nil {
			return result, fmt.Errorf("更新失败（%v），已还原旧程序，但未能确认旧版可用：%w", err, restartErr)
		}
		return result, fmt.Errorf("更新失败，已恢复旧程序并通过连接测试：%w", err)
	}
	keep = false
	return s.finishAgentUpdate(ctx, node, req.CredentialID, config.pending, false)
}

func (s *Studio) finishAgentUpdate(ctx context.Context, node AgentNode, credentialID string, pending int, enroll bool) (AgentUpdateResult, error) {
	action := "更新"
	if enroll {
		action = "登记证书"
	}
	result, err := s.finishAgentMaintenance(ctx, node, credentialID, action)
	result.EnrollmentOnly = enroll
	if pending != 0 {
		result.Warning = strings.TrimSpace(result.Warning + fmt.Sprintf(" 另有 %d 个控制端待登记证书，可在各自桌面端选择「仅登记证书」，无需重启 Agent。", pending))
	}
	return result, err
}

func (s *Studio) restartAndProbe(ctx context.Context, id string, target deployHost, conn *ssh.Client, old string, report func(string)) error {
	if err := target.restart(conn, old); err != nil {
		return fmt.Errorf("无法确认 Agent 重启成功：%w", err)
	}
	// 丢弃旧的 WebSocket，只有新握手和 Ping 均成功才算完成。
	s.agents.reload(id)
	report("重新连接并测试 Agent")
	if err := s.waitAgent(ctx, id); err != nil {
		return fmt.Errorf("Agent 已重启，但连接测试失败：%w", err)
	}
	return nil
}

func (s *Studio) finishAgentMaintenance(ctx context.Context, node AgentNode, credentialID, action string) (AgentUpdateResult, error) {
	var result AgentUpdateResult
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		current, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", node.ID), "record")
		if err != nil {
			return err
		}
		if current.Management != agentEnabled || current.Address != node.Address {
			return errors.New("节点已改变")
		}
		result.Version = current.Version
		if current.SSHCredentialID == credentialID {
			return nil
		}
		current.SSHCredentialID = credentialID
		return writeAgentNode(tx, current)
	})
	if err != nil {
		result.Warning = action + "已完成，但未能记住 SSH 凭证：" + err.Error()
	}
	s.changed()
	return result, nil
}

const updateDir = ".buildstudio-update"
const agentConfigLimit = 1 << 20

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

// 只读取真实安装目录内的常规文件，不跟随指向其他位置的链接。
func (target deployHost) readInstallation(files *sftp.Client) ([]byte, error) {
	info, err := files.Lstat(target.dir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("未找到一键部署目录 %s，请检查 SSH 账户和 Agent 端口", target.dir)
	}
	for _, name := range []string{"buildstudio-agent", "agent.json"} {
		info, err := files.Lstat(path.Join(target.dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("安装目录缺少常规文件 %s，已停止操作", name)
		}
	}
	config, err := files.Open(path.Join(target.dir, "agent.json"))
	if err != nil {
		return nil, errors.New("无法读取远端 agent.json")
	}
	defer config.Close()
	data, err := io.ReadAll(io.LimitReader(config, agentConfigLimit+1))
	if err != nil || len(data) > agentConfigLimit {
		clear(data)
		return nil, errors.New("无法读取远端 agent.json 或文件过大")
	}
	return data, nil
}

func (target deployHost) checkConfigUnchanged(files *sftp.Client, expected []byte) error {
	data, err := target.readInstallation(files)
	if err != nil {
		return err
	}
	defer clear(data)
	if !bytes.Equal(data, expected) {
		return errors.New("远端 agent.json 已被其他操作修改，已停止操作，请核对后重试")
	}
	return nil
}

func (target *deployHost) checkLaunchMethod(conn *ssh.Client, files *sftp.Client) error {
	unit, err := files.Lstat(path.Join(target.dir, target.service))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		target.service = ""
	case err != nil || !unit.Mode().IsRegular():
		return errors.New("无法确认原 systemd 服务文件，已停止操作")
	}
	return target.checkRestart(conn)
}

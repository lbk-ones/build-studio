package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path"
	"time"

	p "build-studio/pkg/agentprotocol"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// 覆盖部署也允许重新接入已停用的节点。保留原登记直到新程序启动成功。
func (s *Studio) reserveOverwrite(node AgentNode) (func(), error) {
	release, err := s.reserveMaintenance(node.ID)
	if err != nil {
		return nil, err
	}
	current, err := readJSON[AgentNode](s.db.Model("agent_node").Where("id", node.ID), "record")
	if err != nil || current.Address != node.Address || current.Management == agentRevoked {
		release()
		return nil, errors.New("原节点登记信息已改变，请刷新后重试")
	}
	if err := s.checkAgentWork(current); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// 启动方式由原安装决定，与本次是否勾选开机自启无关。目录不存在时走普通新装检查。
func (target deployHost) previousInstallation(conn *ssh.Client, files *sftp.Client, port string, replaced *AgentNode, nodes []AgentNode, newID string) (*deployHost, error) {
	if _, err := files.Lstat(target.dir); errors.Is(err, fs.ErrNotExist) {
		return nil, target.clearOrphanedUnit(conn)
	} else if err != nil {
		return nil, fmt.Errorf("无法检查原安装目录：%w", err)
	}
	data, err := target.readInstallation(files)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	var cfg struct {
		AgentID string `json:"agentId"`
		Listen  string `json:"listen"`
	}
	if json.Unmarshal(data, &cfg) != nil || !p.ValidID(cfg.AgentID) {
		return nil, errors.New("原 agent.json 无效，无法确认节点身份，未覆盖")
	}
	if _, oldPort, err := net.SplitHostPort(cfg.Listen); err != nil || oldPort != port {
		return nil, errors.New("原 agent.json 的监听端口与目标不符，未覆盖")
	}
	if cfg.AgentID == newID {
		return nil, errors.New("覆盖部署需要新的节点 ID，请重新生成配置")
	}
	if replaced != nil && cfg.AgentID != replaced.ID {
		return nil, errors.New("原 agent.json 的节点 ID 与此地址登记的节点不符，未覆盖")
	}
	for _, node := range nodes {
		if node.ID == cfg.AgentID && replaced == nil {
			return nil, errors.New("原节点已登记在其他地址，请使用原地址覆盖")
		}
	}
	old := target
	old.service = path.Base(old.dir) + ".service"
	if err := old.checkLaunchMethod(conn, files); err != nil {
		return nil, err
	}
	return &old, nil
}

// 先完整上传并校验，随后才停服。临时目录和原目录互为同级，不混用新旧数据。
func (target deployHost) overwrite(ctx context.Context, conn *ssh.Client, files *sftp.Client, old deployHost, upload []deployFile, port string, report func(string)) (string, error) {
	lock := path.Join(old.dir, updateDir)
	if err := files.Mkdir(lock); err != nil {
		return "", fmt.Errorf("无法锁定原安装，请检查 %s 是否有未完成的维护：%w", lock, err)
	}
	defer func() { _ = files.RemoveDirectory(lock) }()

	stage := target
	stage.dir += ".install"
	if err := stage.upload(conn, files, upload, report); err != nil {
		return "", err
	}
	staged := true
	defer func() {
		if staged {
			stage.removeUpload(files, upload)
		}
	}()
	if deadline, ok := ctx.Deadline(); ctx.Err() != nil || ok && time.Until(deadline) < 50*time.Second {
		return "", errors.New("准备耗时过长或部署已取消，尚未停止旧服务")
	}
	if err := old.checkRestart(conn); err != nil {
		return "", err
	}
	if old.service != "" {
		report("停止并移除旧 systemd 服务，刷新服务列表")
	} else {
		report("停止原 Agent 后台进程")
	}
	if err := old.stopForOverwrite(conn); err != nil {
		return "", err
	}

	previous := target.dir + ".previous-" + p.ID()
	if err := files.Rename(target.dir, previous); err != nil {
		return "", fmt.Errorf("旧服务已停止，无法确认原目录移交结果，请检查 %s 和 %s：%w", target.dir, previous, err)
	}
	lock = path.Join(previous, updateDir)
	// 没有发出新启动命令时，可安全回到旧目录和原服务。
	restore := func(cause error) error {
		if err := files.Rename(previous, target.dir); err != nil {
			return fmt.Errorf("%v，无法还原原目录，请检查 %s：%w", cause, previous, err)
		}
		lock = path.Join(target.dir, updateDir)
		if err := old.start(conn); err != nil {
			return fmt.Errorf("%v，已还原原目录，旧服务启动失败：%w", cause, err)
		}
		return fmt.Errorf("覆盖失败，已恢复原服务：%w", cause)
	}
	if err := target.check(conn, port); err != nil {
		return "", restore(err)
	}
	if err := files.Rename(stage.dir, target.dir); err != nil {
		return "", restore(fmt.Errorf("无法启用新安装目录：%w", err))
	}
	staged = false
	report("启动全新 Agent")
	if err := target.start(conn); err != nil {
		return "", fmt.Errorf("%w；原目录仍保留在 %s", err, previous)
	}
	report("清空旧 Agent 的配置、证书和工作数据")
	if err := old.removePrevious(conn, previous); err != nil {
		return fmt.Sprintf("新 Agent 已启动，但旧数据清理未完成，请检查 %s：%v", previous, err), nil
	}
	return "", nil
}

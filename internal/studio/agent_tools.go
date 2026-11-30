package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
)

type AgentToolInstall struct {
	Update          bool     `json:"update"`
	AgentID         string   `json:"agentId"`
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	PackagePath     string   `json:"packagePath"`
	DownloadURL     string   `json:"downloadUrl"`
	SHA256          string   `json:"sha256"`
	InstallType     string   `json:"installType"`
	Executable      string   `json:"executable"`
	VerifyArguments []string `json:"verifyArguments"`
}

type AgentOperation struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Label   string `json:"label"`
	Message string `json:"message"`
}

func (s *Studio) AgentOperations(agentID string) ([]AgentOperation, error) {
	rows, err := s.db.Model("agent_command").Where("agent_id", agentID).WhereIn("kind", []string{p.ToolInspect, p.ToolInstall, p.ToolRemove, p.ToolUpdate}).
		Order("rowid DESC").Limit(30).All()
	if err != nil {
		return nil, err
	}
	result := make([]AgentOperation, 0, len(rows))
	for _, row := range rows {
		var spec p.ToolSpec
		_ = json.Unmarshal(row["payload"].Bytes(), &spec)
		var ack p.Ack
		_ = json.Unmarshal(row["result"].Bytes(), &ack)
		label := strings.TrimSpace(spec.Name + " " + spec.Version)
		switch row["kind"].String() {
		case p.ToolRemove:
			label = "卸载 " + label
		case p.ToolUpdate:
			label = "升级 " + label
		}
		result = append(result, AgentOperation{ID: row["id"].String(), Kind: row["kind"].String(),
			Status: row["status"].String(), Label: label, Message: ack.Message})
	}
	return result, nil
}

func (s *Studio) InspectAgentTools(agentID string) error {
	if !s.agents.online(agentID) {
		return fmt.Errorf("节点未连接")
	}
	cmd := p.TaskCommand{CommandID: p.ID()}
	data, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return queueAgentCommand(s.db, agentID, "", p.ToolInspect, cmd.CommandID, data)
}

func (s *Studio) QueryAgentTask(executionID string) error {
	row, err := s.db.Model("agent_remote_task").Where("task_id", executionID).One()
	if err != nil {
		return err
	}
	if len(row) == 0 {
		return fmt.Errorf("执行记录未关联 Agent")
	}
	cmd := p.TaskCommand{TaskRef: p.TaskRef{TaskID: executionID, Attempt: row["attempt"].Int()}, CommandID: p.ID()}
	data, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return queueAgentCommand(s.db, row["agent_id"].String(), executionID, p.TaskQuery, cmd.CommandID, data)
}

func (s *Studio) InstallAgentTool(ctx context.Context, request AgentToolInstall) error {
	if !s.agents.online(request.AgentID) {
		return fmt.Errorf("节点未连接")
	}
	tool, err := s.findTool(request.Name)
	if err != nil {
		return err
	}
	if !p.ValidLabel(tool.Name) || !p.ValidLabel(request.Version) || !p.ValidSHA(request.SHA256) ||
		(request.PackagePath == "") == (request.DownloadURL == "") || request.InstallType != "zip" && request.InstallType != "tar.gz" {
		return fmt.Errorf("请选择归档来源，填写版本、格式和 SHA-256")
	}
	if _, ok := agentwire.LocalPath(request.Executable); !ok || request.Executable == "." {
		return fmt.Errorf("工具可执行文件必须为包内相对路径")
	}
	node, err := readJSON[AgentNode](s.db.Model("agent_node").Where("id", request.AgentID), "record")
	if err != nil {
		return err
	}
	spec := p.ToolSpec{CommandID: p.ID(), ID: tool.Name + "-" + request.Version,
		ToolRef: p.ToolRef{Name: tool.Name, Version: request.Version}, Platform: node.Capabilities.Platform.OS + "-" + node.Capabilities.Platform.Arch,
		InstallType: request.InstallType, Executable: request.Executable, VerifyArguments: request.VerifyArguments, SHA256: request.SHA256}
	if len(request.VerifyArguments) > 0 {
		spec.VerifyCommand = request.Executable
	}
	var transfer transferRecord
	cleanup := false
	defer func() {
		if cleanup {
			_ = os.RemoveAll(s.agents.transferDir(transfer.ID))
		}
	}()
	if request.PackagePath != "" {
		file, err := os.Open(request.PackagePath)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > agentwire.FileLimit {
			return fmt.Errorf("工具包必须为大小在限制内的普通文件")
		}
		transfer, err = s.agents.prepareDownload(ctx, node.ID, spec.CommandID, filepath.Base(request.PackagePath), func(w io.Writer) error {
			_, err := io.Copy(w, io.LimitReader(agentwire.ContextReader{Context: ctx, Reader: file}, agentwire.FileLimit+1))
			return err
		})
		if err != nil {
			return err
		}
		cleanup = true
		if transfer.SHA256 != request.SHA256 {
			return fmt.Errorf("本地工具包的 SHA-256 不符")
		}
		spec.Package = &transfer.Transfer
	} else {
		address, err := url.Parse(request.DownloadURL)
		if err != nil || address.Scheme != "https" || address.Hostname() == "" || address.User != nil || address.RawQuery != "" {
			return fmt.Errorf("工具包下载地址必须使用不含内嵌凭据的 HTTPS")
		}
		spec.DownloadURL = request.DownloadURL
	}
	data, err := json.Marshal(spec)
	if err != nil || len(data) > p.FrameLimit/2 {
		return fmt.Errorf("安装配置超过协议大小限制")
	}
	kind := p.ToolInstall
	if request.Update {
		kind = p.ToolUpdate
	}
	err = s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		current, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", node.ID), "record")
		if err != nil || current.Management != agentEnabled {
			return fmt.Errorf("节点未启用")
		}
		if transfer.ID != "" {
			if err := insertTransfer(tx, transfer); err != nil {
				return err
			}
		}
		return queueAgentCommand(tx, request.AgentID, "", kind, spec.CommandID, data)
	})
	if err == nil {
		cleanup = false
		s.changed()
	}
	return err
}

func (s *Studio) RemoveAgentTool(agentID, name, version string) error {
	if !s.agents.online(agentID) || !p.ValidLabel(name) || !p.ValidLabel(version) {
		return fmt.Errorf("请选择在线 Agent 上的托管工具版本")
	}
	cmd := p.ToolRemoval{CommandID: p.ID(), ToolRef: p.ToolRef{Name: name, Version: version}}
	data, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return queueAgentCommand(s.db, agentID, "", p.ToolRemove, cmd.CommandID, data)
}

func (s *Studio) AgentExecutions(agentID string) ([]Execution, error) {
	return listJSON[Execution](s.db.Model("execution", "e").InnerJoin("agent_remote_task", "t", "e.id=t.task_id").
		Where("t.agent_id", agentID).Order("e.created_at DESC, e.rowid DESC").Limit(20), "e.record")
}

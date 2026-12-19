package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"build-studio/internal/agentwire"
	"build-studio/internal/toolpreset"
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

type AgentToolPreset struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Versions []string `json:"versions"`
}

type AgentOperation struct {
	ID        string                 `json:"id"`
	Kind      string                 `json:"kind"`
	Status    string                 `json:"status"`
	Label     string                 `json:"label"`
	Message   string                 `json:"message"`
	CreatedAt string                 `json:"createdAt"`
	Progress  *p.ToolInstallProgress `json:"progress,omitempty"`
}

type AgentOperationPage struct {
	Page  int              `json:"page"`
	Total int              `json:"total"`
	Items []AgentOperation `json:"items"`
}

const agentHistoryPageSize = 5

func agentHistoryPage(page, total int) int {
	return min(max(1, page), max(1, (total+agentHistoryPageSize-1)/agentHistoryPageSize))
}

func agentOperationHistory(db modeler, agentID string) *gdb.Model {
	return db.Model("agent_command").Where("agent_id", agentID).Where("history_hidden", 0).
		WhereIn("kind", []string{p.ToolInspect, p.ToolInstall, p.ToolRemove, p.ToolUpdate})
}

func (s *Studio) AgentOperations(ctx context.Context, agentID string, page int) (AgentOperationPage, error) {
	result := AgentOperationPage{Items: []AgentOperation{}}
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		query := agentOperationHistory(tx, agentID)
		total, err := query.Count()
		if err != nil {
			return err
		}
		result.Total, result.Page = total, agentHistoryPage(page, total)
		rows, err := query.Order("created_at DESC, rowid DESC").Page(result.Page, agentHistoryPageSize).All()
		if err != nil {
			return err
		}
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
			var progress *p.ToolInstallProgress
			_ = json.Unmarshal(row["progress"].Bytes(), &progress)
			result.Items = append(result.Items, AgentOperation{ID: row["id"].String(), Kind: row["kind"].String(),
				Status: row["status"].String(), Label: label, Message: ack.Message, CreatedAt: row["created_at"].String(), Progress: progress})
		}
		return nil
	})
	return result, err
}

func (s *Studio) updateToolProgress(ctx context.Context, agentID, commandID string, progress p.ToolInstallProgress, statuses ...string) error {
	data, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	result, err := s.db.Model("agent_command").Ctx(ctx).Where("agent_id", agentID).Where("id", commandID).
		WhereIn("kind", []string{p.ToolInstall, p.ToolUpdate}).WhereIn("status", statuses).
		Where("progress <> ?", string(data)).Update(gdb.Map{"progress": string(data)})
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n > 0 {
		s.changed()
	}
	return err
}

func (s *Studio) ClearAgentOperations(ctx context.Context, agentID string) error {
	// The command queue still needs cleared records for acknowledgements and transfer cleanup.
	_, err := agentOperationHistory(s.db, agentID).Ctx(ctx).Update(gdb.Map{"history_hidden": 1})
	if err == nil {
		s.changed()
	}
	return err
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

func (s *Studio) AgentToolPresets(agentID string) ([]AgentToolPreset, error) {
	node, err := readJSON[AgentNode](s.db.Model("agent_node").Where("id", agentID), "record")
	if err != nil {
		return nil, err
	}
	presets := []AgentToolPreset{}
	if !node.Capabilities.ToolPresets {
		return presets, nil
	}
	platform := node.Capabilities.Platform
	for _, tool := range tools {
		versions := toolpreset.Versions(tool.Name, platform.OS, platform.Arch)
		if len(versions) > 0 {
			presets = append(presets, AgentToolPreset{Name: tool.Name, Label: tool.Label, Versions: versions})
		}
	}
	return presets, nil
}

// 与节点维护互斥，避免在覆盖部署检查完空闲状态后又向旧身份提交工具链操作。
func (s *Studio) agentToolTransaction(ctx context.Context, id string, fn func(gdb.TX, AgentNode) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agents.isUpdating(id) {
		return fmt.Errorf("节点正在维护，请稍后重试")
	}
	return s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		node, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", id), "record")
		if err != nil || node.Management != agentEnabled {
			return fmt.Errorf("节点未启用")
		}
		return fn(tx, node)
	})
}

func (s *Studio) InstallAgentToolPresets(ctx context.Context, agentID, name string, requested []string) (int, error) {
	if !s.agents.online(agentID) {
		return 0, fmt.Errorf("节点未连接")
	}
	if _, err := findTool(name); err != nil {
		return 0, err
	}
	if len(requested) == 0 {
		return 0, fmt.Errorf("请选择要安装的版本")
	}
	queued := 0
	err := s.agentToolTransaction(ctx, agentID, func(tx gdb.TX, node AgentNode) error {
		if !node.Capabilities.ToolPresets {
			return fmt.Errorf("请启用支持一键安装的 Agent")
		}
		platform := node.Capabilities.Platform
		versions := toolpreset.Versions(name, platform.OS, platform.Arch)
		for _, version := range requested {
			if !slices.Contains(versions, version) {
				return fmt.Errorf("Agent %s/%s 没有 %s %s 的安装预设", platform.OS, platform.Arch, name, version)
			}
		}
		for _, version := range versions {
			if !slices.Contains(requested, version) || hasAgentTool(node.Capabilities.Toolchains, name, version) {
				continue
			}
			count, err := tx.Model("agent_command").Where("agent_id", agentID).
				WhereIn("kind", []string{p.ToolInstall, p.ToolUpdate}).
				WhereIn("status", []string{"PENDING", "SENT", "ACKNOWLEDGED"}).
				Where("json_extract(payload, '$.name') = ? AND json_extract(payload, '$.version') = ?", name, version).Count()
			if err != nil {
				return err
			}
			if count > 0 {
				continue
			}
			spec := p.ToolSpec{CommandID: p.ID(), ID: name + "-" + version, ToolRef: p.ToolRef{Name: name, Version: version},
				Platform: platform.OS + "-" + platform.Arch, Preset: true}
			data, err := json.Marshal(spec)
			if err != nil {
				return err
			}
			if err := queueAgentCommand(tx, agentID, "", p.ToolInstall, spec.CommandID, data); err != nil {
				return err
			}
			queued++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if queued > 0 {
		s.changed()
	}
	return queued, nil
}

func (s *Studio) InstallAgentTool(ctx context.Context, request AgentToolInstall) error {
	if !s.agents.online(request.AgentID) {
		return fmt.Errorf("节点未连接")
	}
	tool, err := s.findTool(request.Name)
	if err != nil {
		return err
	}
	if !p.ValidLabel(tool.Name) || !p.ValidToolVersion(request.Version) || !p.ValidSHA(request.SHA256) ||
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
	err = s.agentToolTransaction(ctx, node.ID, func(tx gdb.TX, _ AgentNode) error {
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
	if !s.agents.online(agentID) || !p.ValidLabel(name) || !p.ValidToolVersion(version) {
		return fmt.Errorf("请选择在线 Agent 上的托管工具版本")
	}
	cmd := p.ToolRemoval{CommandID: p.ID(), ToolRef: p.ToolRef{Name: name, Version: version}}
	data, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return s.agentToolTransaction(context.Background(), agentID, func(tx gdb.TX, _ AgentNode) error {
		return queueAgentCommand(tx, agentID, "", p.ToolRemove, cmd.CommandID, data)
	})
}

type AgentExecutionPage struct {
	Page  int         `json:"page"`
	Total int         `json:"total"`
	Items []Execution `json:"items"`
}

func (s *Studio) AgentExecutions(ctx context.Context, agentID string, page int) (AgentExecutionPage, error) {
	result := AgentExecutionPage{Items: []Execution{}}
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		query := tx.Model("execution", "e").InnerJoin("agent_remote_task", "t", "e.id=t.task_id").Where("t.agent_id", agentID)
		total, err := query.Count()
		if err != nil {
			return err
		}
		result.Total, result.Page = total, agentHistoryPage(page, total)
		result.Items, err = listJSON[Execution](query.Order("e.created_at DESC, e.rowid DESC").
			Page(result.Page, agentHistoryPageSize), "e.record")
		return err
	})
	return result, err
}

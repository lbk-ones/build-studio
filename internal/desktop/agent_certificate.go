package desktop

import (
	"context"
	"embed"
	"fmt"

	"build-studio/internal/studio"
)

// Exclude extensionless binaries left by older builds.
//
//go:embed agentbin/*.*
var agentPrograms embed.FS

// GenerateAgentCertificate 在用户选择的目录下生成独立的 Agent 证书目录。
func (s *Service) GenerateAgentCertificate(host string) (*studio.AgentCertificate, error) {
	name, err := studio.AgentCertificateHost(host)
	if err != nil {
		return nil, err
	}
	dir, err := dialogSelection(s.app.Dialog.OpenFile().SetTitle("选择 Agent 证书和私钥的保存目录").
		CanChooseFiles(false).CanChooseDirectories(true).AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || dir == "" {
		return nil, err
	}
	cert, err := studio.GenerateAgentCertificate(name, dir)
	if err != nil {
		return nil, err
	}
	s.certMu.Lock()
	s.generatedCert = cert
	s.certMu.Unlock()
	return cert, nil
}

// DeployAgent 只允许上传本次生成的证书私钥和桌面端内置的 Agent，不接受前端传入的本机路径。
func (s *Service) DeployAgent(ctx context.Context, request studio.AgentDeployRequest) (studio.AgentDeployResult, error) {
	s.certMu.Lock()
	cert := s.generatedCert
	s.certMu.Unlock()
	if cert == nil || request.Node.TLSCertificate == nil || *request.Node.TLSCertificate != cert.PEM {
		return studio.AgentDeployResult{}, fmt.Errorf("请先在当前窗口生成部署证书")
	}
	return s.core.DeployAgent(ctx, request, *cert, agentPrograms, func(stage string) {
		s.app.Event.Emit("agent:deploy", map[string]string{"id": request.Node.ID, "stage": stage})
	})
}

func (s *Service) AgentUpdateCredentials(id string) ([]studio.Credential, error) {
	return s.core.AgentUpdateCredentials(id)
}

func (s *Service) UpdateAgent(ctx context.Context, request studio.AgentUpdateRequest) (studio.AgentUpdateResult, error) {
	return s.core.UpdateAgent(ctx, request, agentPrograms, func(stage string) {
		s.app.Event.Emit("agent:update", map[string]string{"id": request.NodeID, "stage": stage})
	})
}

// RestartAgent 使用原部署账户重启已安装的 Agent，并重新连接测试。
func (s *Service) RestartAgent(ctx context.Context, request studio.AgentUpdateRequest) (studio.AgentUpdateResult, error) {
	return s.core.RestartAgent(ctx, request, func(stage string) {
		s.app.Event.Emit("agent:restart", map[string]string{"id": request.NodeID, "stage": stage})
	})
}

// PickAgentCertificate 只导入服务器的公钥证书。
func (s *Service) PickAgentCertificate() (*studio.AgentCertificate, error) {
	path, err := dialogSelection(s.app.Dialog.OpenFile().SetTitle("选择 Agent 服务器证书 server.crt").
		AddFilter("PEM 服务器证书", "*.crt;*.pem;*.cer").CanChooseFiles(true).
		CanChooseDirectories(false).AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || path == "" {
		return nil, err
	}
	return studio.ReadAgentCertificate(path)
}

package desktop

import "build-studio/internal/studio"

// GenerateAgentCertificate 在用户选择的目录下生成独立的 Agent 证书目录。
func (s *Service) GenerateAgentCertificate(host string) (*studio.AgentCertificate, error) {
	name, err := studio.AgentCertificateHost(host)
	if err != nil {
		return nil, err
	}
	dir, err := s.app.Dialog.OpenFile().SetTitle("选择 Agent 证书和私钥的保存目录").
		CanChooseFiles(false).CanChooseDirectories(true).AttachToWindow(s.window).PromptForSingleSelection()
	if err != nil || dir == "" {
		return nil, err
	}
	return studio.GenerateAgentCertificate(name, dir)
}

// PickAgentCertificate 只导入服务器的公钥证书。
func (s *Service) PickAgentCertificate() (*studio.AgentCertificate, error) {
	path, err := s.app.Dialog.OpenFile().SetTitle("选择 Agent 服务器证书 server.crt").
		AddFilter("PEM 服务器证书", "*.crt;*.pem;*.cer").CanChooseFiles(true).
		CanChooseDirectories(false).AttachToWindow(s.window).PromptForSingleSelection()
	if err != nil || path == "" {
		return nil, err
	}
	return studio.ReadAgentCertificate(path)
}

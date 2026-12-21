package desktop

import (
	"context"

	"build-studio/internal/studio"
	p "build-studio/pkg/agentprotocol"
)

func (s *Service) Agents() ([]studio.AgentNode, error) {
	nodes, err := s.core.Agents()
	studio.DescribeAgentVersions(nodes, agentPrograms)
	return nodes, err
}

func (s *Service) AgentMonitorHistory(id string) []studio.AgentSample {
	return s.core.AgentMonitorHistory(id)
}

func (s *Service) AddAgent(request studio.AgentNodeRequest) (studio.AgentNode, error) {
	return s.core.AddAgent(request)
}

func (s *Service) SaveAgent(request studio.AgentNodeRequest) (studio.AgentNode, error) {
	return s.core.SaveAgent(request)
}

func (s *Service) CreateAgentConfig() (string, error) { return s.core.CreateAgentConfig() }

func (s *Service) AgentControllerCertificate(id string) (string, error) {
	return s.core.AgentControllerCertificate(id)
}

func (s *Service) DeleteAgent(id string) error { return s.core.DeleteAgent(id) }

func (s *Service) TestAgent(ctx context.Context, id string) error { return s.core.TestAgent(ctx, id) }

func (s *Service) AgentTerminalOpen(ctx context.Context, id string, cols, rows int, filesOnly bool) (studio.SSHConnection, error) {
	return s.core.AgentTerminalOpen(ctx, id, cols, rows, filesOnly)
}

func (s *Service) StartAgentShell(ctx context.Context, id, name string) (string, error) {
	return s.core.StartAgentShell(ctx, id, name)
}

func (s *Service) ReadAgentShell(ctx context.Context, id, runID string) (p.ShellEvent, error) {
	return s.core.ReadAgentShell(ctx, id, runID)
}

func (s *Service) StopAgentShell(ctx context.Context, id, runID string) error {
	return s.core.StopAgentShell(ctx, id, runID)
}

func (s *Service) InspectAgentTools(id string) error { return s.core.InspectAgentTools(id) }

func (s *Service) AgentOperations(ctx context.Context, id string, page int) (studio.AgentOperationPage, error) {
	return s.core.AgentOperations(ctx, id, page)
}

func (s *Service) ClearAgentOperations(ctx context.Context, id string) error {
	return s.core.ClearAgentOperations(ctx, id)
}

func (s *Service) AgentToolPresets(id string) ([]studio.AgentToolPreset, error) {
	return s.core.AgentToolPresets(id)
}

func (s *Service) InstallAgentToolPresets(ctx context.Context, id, name string, versions []string) (int, error) {
	return s.core.InstallAgentToolPresets(ctx, id, name, versions)
}

func (s *Service) InstallAgentTool(ctx context.Context, request studio.AgentToolInstall) error {
	return s.core.InstallAgentTool(ctx, request)
}

func (s *Service) RemoveAgentTool(id, name, version string) error {
	return s.core.RemoveAgentTool(id, name, version)
}

func (s *Service) AgentExecutions(ctx context.Context, id string, page int) (studio.AgentExecutionPage, error) {
	return s.core.AgentExecutions(ctx, id, page)
}

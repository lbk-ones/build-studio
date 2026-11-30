package desktop

import (
	"context"

	"build-studio/internal/studio"
)

func (s *Service) Agents() ([]studio.AgentNode, error) { return s.core.Agents() }

func (s *Service) AgentSettings() studio.AgentSettings { return s.core.AgentSettings() }

func (s *Service) SaveAgent(id, name string, tags []string, concurrency int, enabled bool) error {
	return s.core.SaveAgent(id, name, tags, concurrency, enabled)
}

func (s *Service) DeleteAgent(id string) error { return s.core.DeleteAgent(id) }

func (s *Service) PairAgent(id string) (studio.AgentPairing, error) { return s.core.PairAgent(id) }

func (s *Service) TestAgent(ctx context.Context, id string) error { return s.core.TestAgent(ctx, id) }

func (s *Service) InspectAgentTools(id string) error { return s.core.InspectAgentTools(id) }

func (s *Service) AgentOperations(id string) ([]studio.AgentOperation, error) {
	return s.core.AgentOperations(id)
}

func (s *Service) InstallAgentTool(ctx context.Context, request studio.AgentToolInstall) error {
	return s.core.InstallAgentTool(ctx, request)
}

func (s *Service) RemoveAgentTool(id, name, version string) error {
	return s.core.RemoveAgentTool(id, name, version)
}

func (s *Service) AgentExecutions(id string) ([]studio.Execution, error) {
	return s.core.AgentExecutions(id)
}

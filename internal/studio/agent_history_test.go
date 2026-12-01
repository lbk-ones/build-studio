package studio

import (
	"fmt"
	"testing"

	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
)

func TestAgentHistoryPagingAndClear(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	node, other := p.ID(), p.ID()
	for _, id := range []string{node, other} {
		if err := writeAgentNode(s.db, AgentNode{ID: id, Management: agentDisabled}); err != nil {
			t.Fatal(err)
		}
	}
	operations, runs := make([]string, 7), make([]string, 7)
	for i := len(operations) - 1; i >= 0; i-- {
		createdAt := fmt.Sprintf("2026-01-%02dT00:00:00.000000000Z", i+1)
		operations[i], runs[i] = p.ID(), p.ID()
		if err := queueAgentCommand(s.db, node, "", p.ToolInspect, operations[i], nil); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			// Old records have no submission timestamp.
			createdAt = ""
		}
		if _, err := s.db.Model("agent_command").Where("id", operations[i]).Update(gdb.Map{"created_at": createdAt}); err != nil {
			t.Fatal(err)
		}
		run := Execution{ID: runs[i], ProjectID: "pipeline-test", AgentID: node, Status: Succeeded,
			CreatedAt: fmt.Sprintf("2026-01-%02dT00:00:00.000000000Z", i+1)}
		if err := s.insertExecution(&run, Plan{}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Model("agent_remote_task").Insert(gdb.Map{"task_id": run.ID, "agent_id": node, "attempt": 1}); err != nil {
			t.Fatal(err)
		}
	}
	for _, check := range []struct{ request, page, count, first, last int }{{1, 1, 5, 6, 2}, {4, 2, 2, 1, 0}} {
		ops, err := s.AgentOperations(ctx, node, check.request)
		if err != nil || ops.Page != check.page || ops.Total != 7 || len(ops.Items) != check.count ||
			ops.Items[0].ID != operations[check.first] || ops.Items[check.count-1].ID != operations[check.last] {
			t.Fatalf("operations page %d: %+v, %v", check.request, ops, err)
		}
		executions, err := s.AgentExecutions(ctx, node, check.request)
		if err != nil || executions.Page != check.page || executions.Total != 7 || len(executions.Items) != check.count ||
			executions.Items[0].ID != runs[check.first] || executions.Items[check.count-1].ID != runs[check.last] {
			t.Fatalf("execution page %d: %+v, %v", check.request, executions, err)
		}
	}
	if err := queueAgentCommand(s.db, other, "", p.ToolInspect, p.ID(), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearAgentOperations(ctx, node); err != nil {
		t.Fatal(err)
	}
	ops, err := s.AgentOperations(ctx, node, 2)
	if err != nil || ops.Page != 1 || ops.Total != 0 || len(ops.Items) != 0 {
		t.Fatalf("cleared operations: %+v, %v", ops, err)
	}
	active, err := s.db.Model("agent_command").Where("agent_id", node).Where("status", "PENDING").Count()
	if err != nil || active != 7 {
		t.Fatalf("clearing operation history changed queued commands: %d, %v", active, err)
	}
	ops, err = s.AgentOperations(ctx, other, 1)
	if err != nil || ops.Total != 1 {
		t.Fatalf("clearing affected another node's history: %+v, %v", ops, err)
	}
	executions, err := s.AgentExecutions(ctx, node, 1)
	if err != nil || executions.Total != 7 {
		t.Fatalf("clearing affected execution history: %+v, %v", executions, err)
	}
	newID := p.ID()
	if err := queueAgentCommand(s.db, node, "", p.ToolInspect, newID, nil); err != nil {
		t.Fatal(err)
	}
	ops, err = s.AgentOperations(ctx, node, 1)
	if err != nil || len(ops.Items) != 1 || ops.Items[0].ID != newID || ops.Items[0].CreatedAt == "" {
		t.Fatalf("new operation not visible after clearing: %+v, %v", ops, err)
	}
}

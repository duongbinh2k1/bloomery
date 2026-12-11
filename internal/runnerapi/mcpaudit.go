package runnerapi

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// MCP pin mismatch (ADR 0025): its own audit action and event, so admins
// can follow servers whose tools change under a reviewed spec without
// reading task errors.
const (
	AuditActionMcpPinMismatch = "mcp.pin_mismatch"
	EventMcpPinMismatch       = "dev.bloomery.mcp.pin_mismatch"
)

// pinMismatch records a task the runner failed because its MCP gateway
// refused an unpinned tool or saw a pinned tool change. The runner's
// message names the servers and tools; the JobSpec names the servers the
// task could reach.
func pinMismatch(ctx context.Context, q *db.Queries, org pgtype.UUID, actor string, t db.Task, msg string, now time.Time) error {
	var spec struct {
		Agent *struct {
			McpServers []struct {
				Name string `json:"name"`
			} `json:"mcpServers"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return fmt.Errorf("decode jobspec: %w", err)
	}
	servers := []string{}
	if spec.Agent != nil {
		for _, m := range spec.Agent.McpServers {
			servers = append(servers, m.Name)
		}
	}
	tid := audit.UUIDString(t.ID)
	data := map[string]any{"taskId": tid, "runId": audit.UUIDString(t.RunID), "servers": servers, "violations": msg}
	return auditEvent(ctx, q, org, actor, AuditActionMcpPinMismatch, "task/"+tid, EventMcpPinMismatch, data, now)
}

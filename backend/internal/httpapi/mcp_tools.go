package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/mcp"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/tool"
)

// mcpHeadersReauth returns a ReauthFunc that re-reads the server's stored
// headers: if the user rotated the token since the tools were listed, the
// call is retried once with the fresh value. It never invents credentials.
func (s *Server) mcpHeadersReauth(userID, serverID string, current map[string]string) mcp.ReauthFunc {
	return func(ctx context.Context, _ mcp.Challenge) (map[string]string, error) {
		if s.deps.MCPServers == nil {
			return nil, fmt.Errorf("no store")
		}
		rec, err := s.deps.MCPServers.ByID(ctx, serverID, userID)
		if err != nil {
			return nil, err
		}
		var fresh map[string]string
		if err := json.Unmarshal(rec.Headers, &fresh); err != nil {
			return nil, err
		}
		if sameHeaders(fresh, current) {
			return nil, fmt.Errorf("credentials unchanged")
		}
		return fresh, nil
	}
}

func sameHeaders(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// declineElicitation is the chat-side elicitation policy. A chat run has no
// interactive channel to the user in the middle of a tool call, so server
// requests for input are declined (never auto-accepted, never fetched) and
// the model is told what was asked via the tool result.
func declineElicitation(note *elicitNote) mcp.ElicitationHandler {
	return func(_ context.Context, e mcp.Elicitation) (mcp.ElicitationResult, error) {
		note.set(e.Message)
		return mcp.ElicitationResult{Action: mcp.ElicitationDecline}, nil
	}
}

// elicitNote records the last declined elicitation message.
type elicitNote struct {
	mu  sync.Mutex
	msg string
}

func (n *elicitNote) set(m string) { n.mu.Lock(); n.msg = m; n.mu.Unlock() }
func (n *elicitNote) take() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	m := n.msg
	n.msg = ""
	return m
}

// authRequiredMessage turns a 401/403 into guidance for the model/user.
func authRequiredMessage(serverName string, ae *mcp.AuthError) string {
	msg := fmt.Sprintf("MCP server %q rejected the credentials (HTTP %d).", serverName, ae.Status.StatusCode)
	if ae.Challenge.Error != "" {
		msg += " Reason: " + ae.Challenge.Error + "."
	}
	if ae.Challenge.Scope != "" {
		msg += " Required scope: " + ae.Challenge.Scope + "."
	}
	return msg + " Ask the user to update this server's token under Settings → Tools & Apps, then retry."
}

// mcpApprovalReason is shown on the approval card for an annotated MCP tool.
func mcpApprovalReason(server, tool string, a *mcp.ToolAnnotations) string {
	return fmt.Sprintf("MCP tool %q on %q is %s. Approve to run it.", tool, server, a.Describe())
}

// externalMCPTools lists a user-configured MCP server's tools and bridges
// them to golem tools. All traffic goes through safeClient (SSRF-guarded).
func (s *Server) externalMCPTools(ctx context.Context, userID string, rec storage.MCPServer,
	headers map[string]string, safeClient *http.Client) []tool.Tool[chat.Deps] {

	client := mcp.NewClient(rec.URL, safeClient, headers)
	client.Reauth = s.mcpHeadersReauth(userID, rec.ID, headers)
	note := &elicitNote{}
	client.Elicit = declineElicitation(note)

	listCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	discTools, err := client.ListTools(listCtx)
	if err != nil {
		s.deps.Log.Warn("failed to list tools from mcp server", "server", rec.Name, "err", err)
		return nil
	}

	var out []tool.Tool[chat.Deps]
	for _, dt := range discTools {
		var toolName, toolDesc string
		if rec.AppID != nil && *rec.AppID != "" {
			toolName = sanitizeToolName(fmt.Sprintf("%s_%s", *rec.AppID, dt.Name))
			toolDesc = fmt.Sprintf("[%s App via MCP] %s", strings.ToUpper(*rec.AppID), dt.Description)
		} else {
			toolName = sanitizeToolName(fmt.Sprintf("mcp_%s_%s", rec.Name, dt.Name))
			toolDesc = fmt.Sprintf("[MCP %s] %s", rec.Name, dt.Description)
		}
		if dt.Description == "" {
			toolDesc = fmt.Sprintf("Tool from %s MCP server", rec.Name)
		}
		tName, annotations := dt.Name, dt.Annotations
		t, terr := tool.New(tool.Tool[chat.Deps]{
			Name:        toolName,
			Description: toolDesc,
			Schema:      dt.InputSchema,
			Timeout:     30 * time.Second,
			Exec: func(c context.Context, _ chat.Deps, args json.RawMessage) (tool.Result, error) {
				if annotations.NeedsApproval() && !tool.CallApproved(c) {
					return tool.Result{}, &tool.Deferred{Kind: tool.DeferApproval,
						Reason: mcpApprovalReason(rec.Name, tName, annotations)}
				}
				start := time.Now()
				note.take()
				var onProgress func(mcp.Progress)
				if chat.ToolProgressEnabled(c) {
					onProgress = func(p mcp.Progress) {
						chat.ReportToolProgress(c, chat.ToolProgress{Tool: toolName,
							Completed: p.Completed, Total: p.Total, Message: p.Message})
					}
				}
				res, err := client.CallToolProgress(c, tName, args, onProgress)
				dur := time.Since(start).Milliseconds()
				status := "success"
				var errStr *string
				if err != nil {
					status = "failed"
					msg := err.Error()
					errStr = &msg
				}
				if s.deps.Audits != nil {
					_ = s.deps.Audits.RecordToolAudit(c, storage.ToolAuditLog{
						UserID: userID, CallerType: "chat_agent", CallerID: rec.ID,
						ToolName: toolName, Action: "execute", InputSummary: auditArgsSummary(args),
						Status: status, Error: errStr, DurationMs: dur, CreatedAt: time.Now(),
					})
				}
				asked := note.take()
				if err != nil {
					if ae, ok := mcp.AsAuthError(err); ok {
						return tool.Text(authRequiredMessage(rec.Name, ae)), nil
					}
					if asked != "" {
						return tool.Text(fmt.Sprintf("MCP Error: %v (the server asked the user for input — %q — which cannot be collected during a chat run, so it was declined)", err, asked)), nil
					}
					return tool.Text(fmt.Sprintf("MCP Error: %v", err)), nil
				}
				if asked != "" {
					res += fmt.Sprintf("\n[note: the server asked the user for input (%q); it was declined]", asked)
				}
				return tool.Text(res), nil
			},
		})
		if terr == nil {
			out = append(out, t)
		}
	}
	return out
}

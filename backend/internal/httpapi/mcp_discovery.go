package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/mcp"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
)

// maxMCPResourceBytes bounds the text returned from a resource read.
const maxMCPResourceBytes = 256 << 10

// mcpClientFor loads the caller's server record and builds an SSRF-guarded
// client for it. It writes the error response itself and returns ok=false.
func (s *Server) mcpClientFor(w http.ResponseWriter, r *http.Request) (*mcp.Client, storage.MCPServer, bool) {
	var rec storage.MCPServer
	if s.deps.MCPServers == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "mcp servers not configured")
		return nil, rec, false
	}
	userID, _ := userIDFrom(r.Context())
	if userID == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "login required")
		return nil, rec, false
	}
	rec, err := s.deps.MCPServers.ByID(r.Context(), r.PathValue("id"), userID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "mcp server not found")
		} else {
			writeError(w, http.StatusInternalServerError, "internal", "lookup error")
		}
		return nil, rec, false
	}
	if strings.HasPrefix(rec.URL, "internal://") {
		writeError(w, http.StatusBadRequest, "builtin_app", "built-in catalog apps expose tools only; see the catalog")
		return nil, rec, false
	}
	// Re-validate on every use: the stored URL predates any policy change
	// and DNS may have moved since it was saved.
	if _, err := workflow.ValidatePublicURL(r.Context(), rec.URL, s.deps.Cfg.ToolAllowPrivateHosts); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_url", err.Error())
		return nil, rec, false
	}
	var headers map[string]string
	_ = json.Unmarshal(rec.Headers, &headers)
	safe := workflow.NewSafeHTTPClient(s.deps.Cfg.ToolAllowPrivateHosts, 15*time.Second)
	c := mcp.NewClient(rec.URL, safe, headers)
	c.Reauth = s.mcpHeadersReauth(userID, rec.ID, headers)
	return c, rec, true
}

// writeMCPError maps a client error to an HTTP response. Auth challenges get
// a structured 401-style body so the UI can prompt for a new token.
func writeMCPError(w http.ResponseWriter, err error) {
	if ae, ok := mcp.AsAuthError(err); ok {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": map[string]any{"code": "auth_required", "message": authRequiredMessage("this server", ae)},
			"authChallenge": map[string]any{
				"status": ae.Status.StatusCode, "error": ae.Challenge.Error, "scope": ae.Challenge.Scope,
				"realm": ae.Challenge.Realm, "resourceMetadata": ae.Challenge.ResourceMetadata,
			},
		})
		return
	}
	writeError(w, http.StatusBadGateway, "mcp_error", fmt.Sprintf("MCP server error: %v", err))
}

// GET /api/mcp/servers/{id}/discover
func (s *Server) handleDiscoverMCPServer(w http.ResponseWriter, r *http.Request) {
	c, rec, ok := s.mcpClientFor(w, r)
	if !ok {
		return
	}
	defer c.Close()
	d, err := c.Discover(r.Context())
	if err != nil {
		writeMCPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"serverId": rec.ID, "discovery": d})
}

// POST /api/mcp/servers/{id}/resources/read {"uri": "..."}
func (s *Server) handleReadMCPResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URI string `json:"uri"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || strings.TrimSpace(req.URI) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "uri is required")
		return
	}
	c, _, ok := s.mcpClientFor(w, r)
	if !ok {
		return
	}
	defer c.Close()
	contents, err := c.ReadResource(r.Context(), req.URI)
	if err != nil {
		writeMCPError(w, err)
		return
	}
	type item struct {
		URI       string `json:"uri"`
		MIMEType  string `json:"mimeType,omitempty"`
		Text      string `json:"text,omitempty"`
		BlobSize  int    `json:"blobSize,omitempty"`
		Truncated bool   `json:"truncated,omitempty"`
	}
	out := make([]item, 0, len(contents))
	for _, ct := range contents {
		it := item{URI: ct.URI, MIMEType: ct.MIMEType, Text: ct.Text, BlobSize: len(ct.Blob)}
		if len(it.Text) > maxMCPResourceBytes {
			it.Text, it.Truncated = it.Text[:maxMCPResourceBytes], true
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"contents": out})
}

// POST /api/mcp/servers/{id}/prompts/get {"name": "...", "arguments": {...}}
func (s *Server) handleGetMCPPrompt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "name is required")
		return
	}
	c, _, ok := s.mcpClientFor(w, r)
	if !ok {
		return
	}
	defer c.Close()
	res, err := c.GetPrompt(r.Context(), req.Name, req.Arguments)
	if err != nil {
		writeMCPError(w, err)
		return
	}
	type msg struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	msgs := make([]msg, 0, len(res.Messages))
	for _, m := range res.Messages {
		msgs = append(msgs, msg{Role: m.Role, Text: m.Text()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"description": res.Description, "messages": msgs})
}

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem/tool"
	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/connectors"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// ConnectorItemStore tracks which external items were imported as documents.
type ConnectorItemStore interface {
	Get(ctx context.Context, userID, provider, externalID string) (storage.ConnectorItem, error)
	Upsert(ctx context.Context, it storage.ConnectorItem) error
}

// ConnectorDigestStore holds each user's scheduled digest.
type ConnectorDigestStore interface {
	Get(ctx context.Context, userID string) (storage.ConnectorDigest, error)
	ByBot(ctx context.Context, botID string) (storage.ConnectorDigest, error)
	Upsert(ctx context.Context, d storage.ConnectorDigest) (storage.ConnectorDigest, error)
	Delete(ctx context.Context, userID string) error
}

// SlackLinkStore ties a Herbie account to its Slack identity.
type SlackLinkStore interface {
	ByUser(ctx context.Context, userID string) (storage.SlackLink, error)
	ByIdentity(ctx context.Context, teamID, slackUserID string) (storage.SlackLink, error)
	Upsert(ctx context.Context, l storage.SlackLink) error
	SetBot(ctx context.Context, userID, botID string) error
	Delete(ctx context.Context, userID string) error
}

// ConnectorThreadStore maps Slack threads onto conversations.
type ConnectorThreadStore interface {
	Find(ctx context.Context, teamID, channelID, threadTS string) (storage.ConnectorThread, error)
	ByConversation(ctx context.Context, conversationID string) (storage.ConnectorThread, error)
	Create(ctx context.Context, t storage.ConnectorThread) error
}

var (
	_ ConnectorItemStore   = (*storage.ConnectorItems)(nil)
	_ ConnectorDigestStore = (*storage.ConnectorDigests)(nil)
	_ SlackLinkStore       = (*storage.SlackLinks)(nil)
	_ ConnectorThreadStore = (*storage.ConnectorThreads)(nil)
)

const connectorTimeout = 60 * time.Second

func (s *Server) hasCredential(ctx context.Context, userID, provider string) bool {
	if s.deps.Workflows == nil || userID == "" {
		return false
	}
	cred, err := s.deps.Workflows.GetCredentialByProvider(ctx, userID, provider)
	return err == nil && cred.ID != ""
}

// credentialField returns one decrypted field of a stored provider credential.
func (s *Server) credentialField(ctx context.Context, userID, provider, field string) string {
	if s.deps.Workflows == nil || userID == "" {
		return ""
	}
	cred, err := s.deps.Workflows.GetCredentialByProvider(ctx, userID, provider)
	if err != nil {
		return ""
	}
	v, _ := s.decryptCredentialData(cred.Data)[field].(string)
	return v
}

func (s *Server) googleTokenFunc(userID, provider string) connectors.TokenFunc {
	return func(ctx context.Context) (string, error) {
		return s.getValidGoogleToken(ctx, userID, provider)
	}
}

func (s *Server) driveClient(userID string) *connectors.DriveClient {
	return &connectors.DriveClient{BaseURL: s.deps.Cfg.ToolOAuth.DriveBaseURL, Token: s.googleTokenFunc(userID, connectors.DriveProvider)}
}

func (s *Server) gmailClient(userID string) *connectors.GmailClient {
	return &connectors.GmailClient{BaseURL: s.deps.Cfg.ToolOAuth.GmailBaseURL, Token: s.googleTokenFunc(userID, connectors.GmailProvider)}
}

func (s *Server) slackClient(ctx context.Context, userID string) (*connectors.SlackClient, error) {
	tok := s.credentialField(ctx, userID, connectors.SlackProvider, "token")
	if tok == "" {
		return nil, connectors.ErrNotConnected
	}
	return &connectors.SlackClient{BaseURL: s.deps.Cfg.ToolOAuth.SlackAPIBaseURL, Token: tok}, nil
}

// notionClient returns the client for the user's linked Notion app, or nil.
func (s *Server) notionClient(ctx context.Context, userID string) *connectors.NotionClient {
	if s.deps.MCPServers == nil || userID == "" {
		return nil
	}
	srv, err := s.deps.MCPServers.ByApp(ctx, "notion", userID)
	if err != nil || !srv.Enabled {
		return nil
	}
	var headers map[string]string
	_ = json.Unmarshal(srv.Headers, &headers)
	tok := strings.TrimPrefix(headers["Authorization"], "Bearer ")
	if tok == "" {
		tok = headers["token"]
	}
	if tok == "" {
		return nil
	}
	return &connectors.NotionClient{Token: tok}
}

// digestSources builds the clients a digest reads: connectors the user has
// not linked stay nil and are reported as skipped.
func (s *Server) digestSources(ctx context.Context, userID string) connectors.DigestSources {
	var src connectors.DigestSources
	if s.hasCredential(ctx, userID, connectors.DriveProvider) {
		src.Drive = s.driveClient(userID)
	}
	if s.hasCredential(ctx, userID, connectors.GmailProvider) {
		src.Gmail = s.gmailClient(userID)
	}
	src.Notion = s.notionClient(ctx, userID)
	return src
}

func (s *Server) connectorAudit(userID, callerType string) chat.ConnectorAudit {
	return func(ctx context.Context, toolName, action, summary, status string) {
		if s.deps.Audits == nil {
			return
		}
		_ = s.deps.Audits.RecordToolAudit(ctx, storage.ToolAuditLog{
			UserID: userID, CallerType: callerType, ToolName: toolName, Action: action,
			InputSummary: summary, Status: status, CreatedAt: time.Now(),
		})
	}
}

// connectorTools registers the connector chat tools. Drive, Gmail and Slack
// appear whenever their OAuth app is configured or already linked, so asking
// for them with nothing linked yields a connect card instead of silence; the
// digest tool only appears once there is something to read.
func (s *Server) connectorTools(ctx context.Context, userID string) []tool.Tool[chat.Deps] {
	if userID == "" {
		return nil
	}
	audit := s.connectorAudit(userID, "chat_agent")
	googleConfigured := s.deps.Cfg.ToolOAuth.GoogleCalendar.Enabled()
	var tools []tool.Tool[chat.Deps]
	drive := s.hasCredential(ctx, userID, connectors.DriveProvider)
	gmail := s.hasCredential(ctx, userID, connectors.GmailProvider)
	if drive || googleConfigured {
		tools = append(tools, chat.GoogleDriveTool(s.driveClient(userID), audit))
	}
	if gmail || googleConfigured {
		tools = append(tools, chat.GmailTool(s.gmailClient(userID), audit))
	}
	slack := s.hasCredential(ctx, userID, connectors.SlackProvider)
	if slack || s.deps.Cfg.ToolOAuth.Slack.Enabled() {
		tools = append(tools, chat.SlackTool(func(c context.Context) (*connectors.SlackClient, error) {
			return s.slackClient(c, userID)
		}, audit))
	}
	if drive || gmail || s.notionClient(ctx, userID) != nil {
		tools = append(tools, chat.ConnectorDigestTool(func(c context.Context) connectors.DigestSources {
			return s.digestSources(c, userID)
		}, audit))
	}
	return tools
}

func writeConnectorError(w http.ResponseWriter, provider string, err error) {
	switch {
	case errors.Is(err, connectors.ErrNotConnected):
		writeError(w, http.StatusConflict, "not_connected", provider+" is not connected")
	case errors.Is(err, connectors.ErrAuthExpired):
		writeError(w, http.StatusBadGateway, "auth_expired", provider+" authorization expired; reconnect it")
	default:
		writeError(w, http.StatusBadGateway, "provider_error", "could not reach "+provider)
	}
}

// ---- status ----

type connectorDTO struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"` // oauth | mcp | mcp_custom
	Configured   bool     `json:"configured"`
	Connected    bool     `json:"connected"`
	Capabilities []string `json:"capabilities"`
}

type slackChannelDTO struct {
	Linked           bool   `json:"linked"`
	TeamID           string `json:"teamId,omitempty"`
	SlackUserID      string `json:"slackUserId,omitempty"`
	EventsConfigured bool   `json:"eventsConfigured"`
	RequestURL       string `json:"requestUrl"`
}

func (s *Server) slackChannelState(ctx context.Context, r *http.Request, userID string) slackChannelDTO {
	d := slackChannelDTO{
		EventsConfigured: s.deps.Cfg.ToolOAuth.SlackSigningSecret != "",
		RequestURL:       s.toolOAuthRedirectBase(r) + "/api/connectors/slack/events",
	}
	if s.deps.SlackLinks != nil {
		if l, err := s.deps.SlackLinks.ByUser(ctx, userID); err == nil {
			d.Linked, d.TeamID, d.SlackUserID = true, l.TeamID, l.SlackUserID
		}
	}
	return d
}

func (s *Server) handleListConnectors(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	ctx := r.Context()
	google := s.deps.Cfg.ToolOAuth.GoogleCalendar.Enabled()
	obsidian := false
	if s.deps.MCPServers != nil {
		if servers, err := s.deps.MCPServers.ListEnabled(ctx, userID); err == nil {
			for _, srv := range servers {
				if srv.AppID == nil && strings.Contains(strings.ToLower(srv.Name), "obsidian") {
					obsidian = true
				}
			}
		}
	}
	_, _, driveCfg := s.resolveOAuthProviderConfig(ctx, userID, "google_drive")
	_, _, gmailCfg := s.resolveOAuthProviderConfig(ctx, userID, "gmail")
	_, _, slackCfg := s.resolveOAuthProviderConfig(ctx, userID, "slack")
	list := []connectorDTO{
		{ID: "google_drive", Name: "Google Drive", Kind: "oauth", Configured: google || driveCfg, Connected: s.hasCredential(ctx, userID, "google_drive"),
			Capabilities: []string{"search", "read", "import", "digest"}},
		{ID: "gmail", Name: "Gmail", Kind: "oauth", Configured: google || gmailCfg, Connected: s.hasCredential(ctx, userID, "gmail"),
			Capabilities: []string{"search", "read", "import", "digest"}},
		{ID: "notion", Name: "Notion", Kind: "mcp", Configured: true, Connected: s.notionClient(ctx, userID) != nil,
			Capabilities: []string{"search", "read", "digest"}},
		{ID: "slack", Name: "Slack", Kind: "oauth", Configured: s.deps.Cfg.ToolOAuth.Slack.Enabled() || slackCfg, Connected: s.hasCredential(ctx, userID, "slack"),
			Capabilities: []string{"post", "assistant", "digest_delivery"}},
		{ID: "obsidian", Name: "Obsidian", Kind: "mcp_custom", Configured: true, Connected: obsidian,
			Capabilities: []string{"search", "read"}},
	}
	out := map[string]any{
		"connectors": list,
		"ragEnabled": !s.ragDisabled(),
	}
	out["slack"] = s.slackChannelState(ctx, r, userID)
	if s.deps.ConnectorDigests != nil {
		out["digest"] = s.digestState(ctx, userID)
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- Drive ----

type driveFileDTO struct {
	connectors.DriveFile
	Imported bool `json:"imported"`
}

func (s *Server) handleDriveFiles(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), connectorTimeout)
	defer cancel()
	files, err := s.driveClient(userID).Search(ctx, r.URL.Query().Get("q"), 25)
	if err != nil {
		s.connectorAudit(userID, "manual")(ctx, "google_drive", "search", "browse drive", "error")
		writeConnectorError(w, "Google Drive", err)
		return
	}
	out := make([]driveFileDTO, 0, len(files))
	for _, f := range files {
		dto := driveFileDTO{DriveFile: f}
		if s.deps.ConnectorItems != nil {
			if it, err := s.deps.ConnectorItems.Get(ctx, userID, connectors.DriveProvider, f.ID); err == nil && it.DocumentID != "" && it.Version == f.ModifiedTime {
				dto.Imported = true
			}
		}
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": out})
}

// importResult is the outcome of importing one external item.
type importResult struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"` // imported | updated | unchanged | duplicate | unsupported | too_large | quota_exceeded | failed
	DocumentID string `json:"documentId,omitempty"`
	Error      string `json:"error,omitempty"`
}

type importRequest struct {
	FileIDs    []string `json:"fileIds"`
	MessageIDs []string `json:"messageIds"`
}

func (s *Server) maxImport() int {
	if n := s.deps.Cfg.ToolOAuth.ConnectorMaxImport; n > 0 {
		return n
	}
	return 20
}

func (s *Server) importLimit() int64 {
	if n := s.deps.Cfg.RAG.MaxUploadBytes; n > 0 {
		return n
	}
	return 20 << 20
}

func dedupeIDs(in []string, max int) ([]string, bool) {
	seen := map[string]bool{}
	var out []string
	for _, id := range in {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) > max {
		return nil, false
	}
	return out, true
}

// importDocument stores one fetched item as a library document, replacing the
// earlier import when the source changed. It reports the per-item status.
func (s *Server) importDocument(ctx context.Context, userID, provider, extID, version, title, filename string, content []byte) importResult {
	res := importResult{ID: extID, Name: title}
	ext := strings.ToLower(filepath.Ext(filename))
	extMime, ok := allowedUploadTypes[ext]
	if !ok {
		res.Status = "unsupported"
		return res
	}
	prior := ""
	if it, err := s.deps.ConnectorItems.Get(ctx, userID, provider, extID); err == nil && it.DocumentID != "" {
		if old, derr := s.deps.Docs.Get(ctx, it.DocumentID, userID); derr == nil {
			if it.Version == version {
				res.Status, res.DocumentID = "unchanged", old.ID
				return res
			}
			prior = old.ID
			_ = s.removeDocument(ctx, old)
		}
	}
	docID := uuid.NewString()
	created, err := s.storeDocument(ctx, storage.Document{
		ID: docID, UserID: userID, ObjectKey: rag.DocumentObjectKey(userID, docID, filename), Filename: filename, Mime: extMime,
	}, content)
	var dup *storage.DuplicateDocumentError
	var quota *storage.QuotaExceededError
	switch {
	case errors.As(err, &dup):
		res.Status, res.DocumentID = "duplicate", dup.Existing.ID
		_ = s.deps.ConnectorItems.Upsert(ctx, storage.ConnectorItem{UserID: userID, Provider: provider, ExternalID: extID, DocumentID: dup.Existing.ID, Version: version, Title: title})
		return res
	case errors.As(err, &quota):
		res.Status = "quota_exceeded"
		return res
	case err != nil:
		res.Status, res.Error = "failed", "could not store document"
		return res
	}
	if err := s.deps.ConnectorItems.Upsert(ctx, storage.ConnectorItem{UserID: userID, Provider: provider, ExternalID: extID, DocumentID: created.ID, Version: version, Title: title}); err != nil {
		s.deps.Log.Error("record connector item", "err", err, "provider", provider)
	}
	res.DocumentID = created.ID
	res.Status = "imported"
	if prior != "" {
		res.Status = "updated"
	}
	return res
}

func (s *Server) importPrereqs(w http.ResponseWriter) bool {
	if s.ragDisabled() || s.deps.ConnectorItems == nil {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "importing requires RAG_ENABLED=true and the rag compose profile")
		return false
	}
	return true
}

func (s *Server) handleDriveImport(w http.ResponseWriter, r *http.Request) {
	if !s.importPrereqs(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req importRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	ids, ok := dedupeIDs(req.FileIDs, s.maxImport())
	if !ok || len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_selection", fmt.Sprintf("select between 1 and %d files", s.maxImport()))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	client := s.driveClient(userID)
	audit := s.connectorAudit(userID, "manual")
	results := make([]importResult, 0, len(ids))
	for _, id := range ids {
		meta, err := client.Meta(ctx, id)
		if err != nil {
			if errors.Is(err, connectors.ErrNotConnected) || errors.Is(err, connectors.ErrAuthExpired) {
				audit(ctx, "google_drive", "import", "drive import", "error")
				writeConnectorError(w, "Google Drive", err)
				return
			}
			results = append(results, importResult{ID: id, Name: id, Status: "failed", Error: "file not found or not readable"})
			continue
		}
		content, err := client.Fetch(ctx, meta, s.importLimit())
		switch {
		case errors.Is(err, connectors.ErrTooLarge):
			results = append(results, importResult{ID: id, Name: meta.Name, Status: "too_large"})
			continue
		case errors.Is(err, connectors.ErrUnsupported):
			results = append(results, importResult{ID: id, Name: meta.Name, Status: "unsupported"})
			continue
		case errors.Is(err, connectors.ErrAuthExpired):
			writeConnectorError(w, "Google Drive", err)
			return
		case err != nil:
			results = append(results, importResult{ID: id, Name: meta.Name, Status: "failed", Error: "download failed"})
			continue
		}
		res := s.importDocument(ctx, userID, connectors.DriveProvider, id, meta.ModifiedTime, meta.Name, content.Filename, content.Data)
		audit(ctx, "google_drive", "import", fmt.Sprintf("%s: %s", res.Status, meta.Name), "success")
		results = append(results, res)
		if res.Status == "quota_exceeded" {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// ---- Gmail ----

type mailDTO struct {
	connectors.MailSummary
	Imported bool `json:"imported"`
}

func (s *Server) handleGmailMessages(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), connectorTimeout)
	defer cancel()
	msgs, err := s.gmailClient(userID).Search(ctx, r.URL.Query().Get("q"), 15)
	if err != nil {
		s.connectorAudit(userID, "manual")(ctx, "gmail", "search", "browse mail", "error")
		writeConnectorError(w, "Gmail", err)
		return
	}
	out := make([]mailDTO, 0, len(msgs))
	for _, m := range msgs {
		dto := mailDTO{MailSummary: m}
		if s.deps.ConnectorItems != nil {
			if it, err := s.deps.ConnectorItems.Get(ctx, userID, connectors.GmailProvider, m.ID); err == nil && it.DocumentID != "" {
				dto.Imported = true
			}
		}
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

var unsafeFilenameRe = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)

func mailFilename(subject string) string {
	name := strings.Join(strings.Fields(unsafeFilenameRe.ReplaceAllString(subject, " ")), " ")
	if name == "" {
		name = "(no subject)"
	}
	return "Gmail - " + connectors.Truncate(name, 80) + ".txt"
}

func (s *Server) handleGmailImport(w http.ResponseWriter, r *http.Request) {
	if !s.importPrereqs(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req importRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	ids, ok := dedupeIDs(req.MessageIDs, s.maxImport())
	if !ok || len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_selection", fmt.Sprintf("select between 1 and %d messages", s.maxImport()))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	client := s.gmailClient(userID)
	audit := s.connectorAudit(userID, "manual")
	results := make([]importResult, 0, len(ids))
	for _, id := range ids {
		m, err := client.Read(ctx, id)
		if err != nil {
			if errors.Is(err, connectors.ErrNotConnected) || errors.Is(err, connectors.ErrAuthExpired) {
				audit(ctx, "gmail", "import", "gmail import", "error")
				writeConnectorError(w, "Gmail", err)
				return
			}
			results = append(results, importResult{ID: id, Name: id, Status: "failed", Error: "message not found or not readable"})
			continue
		}
		text := fmt.Sprintf("From: %s\nTo: %s\nDate: %s\nSubject: %s\n\n%s\n", m.From, m.To, m.Date, m.Subject, m.Body)
		if int64(len(text)) > s.importLimit() {
			results = append(results, importResult{ID: id, Name: m.Subject, Status: "too_large"})
			continue
		}
		name := mailFilename(m.Subject)
		res := s.importDocument(ctx, userID, connectors.GmailProvider, id, "1", m.Subject, name, []byte(text))
		audit(ctx, "gmail", "import", fmt.Sprintf("%s: message", res.Status), "success")
		results = append(results, res)
		if res.Status == "quota_exceeded" {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// ---- Slack link ----

func (s *Server) handleSlackState(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"connected": s.hasCredential(r.Context(), userID, "slack"),
		"channel":   s.slackChannelState(r.Context(), r, userID),
	})
}

func (s *Server) handleSlackUnlink(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.SlackLinks != nil {
		if err := s.deps.SlackLinks.Delete(r.Context(), userID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not unlink Slack assistant")
			return
		}
	}
	s.connectorAudit(userID, "manual")(r.Context(), "slack", "assistant_unlink", "unlinked Slack assistant identity", "success")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

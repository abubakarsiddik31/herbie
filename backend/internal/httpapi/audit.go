package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/reqid"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
)

const (
	auditWriteTimeout = 5 * time.Second
	auditBodyPeekMax  = 1 << 20
	auditResponseMax  = 64 << 10
	auditMaxFields    = 20
)

var auditToken = regexp.MustCompile(`^[A-Za-z0-9._:@-]{1,128}$`)

// auditSpec declares how one privileged route is audited. Summaries are
// built from identifiers and field names only — never values — so a secret
// in a request body or path cannot reach the audit table.
type auditSpec struct {
	// CallerType groups the actor's intent: admin, account, security, share
	// or vault. Tool is the resource and Action a snake_case verb.
	CallerType string
	Tool       string
	Action     string
	// Role, when set, is enforced inside the audit wrapper, so a refusal is
	// recorded as "denied" instead of vanishing before the audit sees it.
	Role string
	// PathValues lists the path wildcards recorded as name=value.
	PathValues []string
	// BodyFields records the JSON body's top-level field names.
	BodyFields bool
	// ResultID records the "id" of the created or updated resource from the
	// response.
	ResultID bool
	// Summary replaces the generated summary for routes whose audit trail
	// predates this scheme.
	Summary func(r *http.Request, body []byte) string
	// SuccessOnly skips failed and denied attempts (public endpoints where
	// failures are attacker-controlled noise).
	SuccessOnly bool
	// ActorRemoved marks routes whose success deletes the acting user: the
	// row then carries no user_id (the actor stays in caller_id).
	ActorRemoved bool
}

// privileged registers pattern on mux behind the audit wrapper. Every route
// that changes access, secrets, sharing or the account, and every admin route,
// goes through here.
func (s *Server) privileged(mux *http.ServeMux, pattern string, spec auditSpec, h http.Handler) {
	if s.auditSpecs == nil {
		s.auditSpecs = map[string]auditSpec{}
	}
	s.auditSpecs[pattern] = spec
	if spec.Role != "" {
		h = requireRole(spec.Role, h)
	}
	mux.Handle(pattern, s.audited(spec, h))
}

type auditWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
	body   bytes.Buffer
}

func (w *auditWriter) WriteHeader(status int) {
	if !w.wrote {
		w.status, w.wrote = status, true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *auditWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status, w.wrote = http.StatusOK, true
	}
	if room := auditResponseMax - w.body.Len(); room > 0 {
		w.body.Write(b[:min(len(b), room)])
	}
	return w.ResponseWriter.Write(b)
}

func (w *auditWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *auditWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) audited(spec auditSpec, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.deps.Audits == nil {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		var body []byte
		if spec.BodyFields || spec.Summary != nil {
			body = peekBody(r)
		}
		actor, _ := userIDFrom(r.Context())
		target := &auditTarget{}
		r = r.WithContext(context.WithValue(r.Context(), auditTargetKey{}, target))
		aw := &auditWriter{ResponseWriter: w, status: http.StatusOK}

		defer func() {
			rec := recover()
			status := aw.status
			if rec != nil {
				status = http.StatusInternalServerError
			}
			if actor == "" {
				actor = target.userID
			}
			s.recordPrivileged(r, spec, actor, status, aw, body, start)
			if rec != nil {
				panic(rec)
			}
		}()
		next.ServeHTTP(aw, r)
	})
}

func (s *Server) recordPrivileged(r *http.Request, spec auditSpec, actor string, status int, aw *auditWriter, body []byte, start time.Time) {
	outcome := "success"
	switch {
	case spec.Role != "" && status == http.StatusForbidden:
		outcome = "denied"
	case status >= http.StatusBadRequest:
		outcome = "failed"
	}
	if spec.SuccessOnly && outcome != "success" {
		return
	}

	entry := storage.ToolAuditLog{
		UserID:       actor,
		CallerType:   spec.CallerType,
		CallerID:     actor,
		ToolName:     spec.Tool,
		Action:       spec.Action,
		InputSummary: s.auditSummary(r, spec, body, aw, outcome),
		Status:       outcome,
		DurationMs:   time.Since(start).Milliseconds(),
		CreatedAt:    time.Now(),
		RequestID:    reqid.From(r.Context()),
	}
	if outcome == "success" && spec.ActorRemoved {
		entry.UserID = ""
	}
	if outcome != "success" {
		if sw := findStatusWriter(aw); sw != nil && sw.errCode != "" {
			code := sw.errCode
			entry.Error = &code
		}
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), auditWriteTimeout)
	defer cancel()
	_ = s.deps.Audits.RecordToolAudit(ctx, entry)
}

func (s *Server) auditSummary(r *http.Request, spec auditSpec, body []byte, aw *auditWriter, outcome string) string {
	if spec.Summary != nil {
		return spec.Summary(r, body)
	}
	var parts []string
	for _, name := range spec.PathValues {
		parts = append(parts, name+"="+safeToken(r.PathValue(name)))
	}
	if spec.BodyFields {
		if fields := jsonFieldNames(body); len(fields) > 0 {
			parts = append(parts, "fields="+strings.Join(fields, ","))
		}
	}
	if spec.ResultID && outcome == "success" {
		if id := responseID(aw.body.Bytes()); id != "" {
			parts = append(parts, "result_id="+safeToken(id))
		}
	}
	return strings.Join(parts, ", ")
}

// peekBody reads the request body for field names and puts it back for the
// handler.
func peekBody(r *http.Request) []byte {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	data, _ := io.ReadAll(io.LimitReader(r.Body, auditBodyPeekMax))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(data))
	return data
}

// decodeJSONObject decodes a single JSON object the way decodeJSON parses
// request bodies (a Decoder over the peeked bytes), so the audit and the
// handler always agree: a body with trailing junk (`{"role":"admin"}x`) is
// applied by the handler and must not produce an empty fields summary.
func decodeJSONObject(body []byte) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

func jsonFieldNames(body []byte) []string {
	obj, ok := decodeJSONObject(body)
	if !ok {
		return nil
	}
	names := make([]string, 0, len(obj))
	for k := range obj {
		names = append(names, safeToken(k))
	}
	sort.Strings(names)
	if len(names) > auditMaxFields {
		names = names[:auditMaxFields]
	}
	return names
}

// auditArgsSummary summarizes tool-call arguments for the audit trail: the
// argument key names only, never the values (S-08 — raw args carry user text
// and passed-on tokens and were persisted forever). Unparseable arguments
// degrade to a marker instead of their raw bytes.
func auditArgsSummary(args []byte) string {
	if len(args) == 0 {
		return ""
	}
	obj, ok := decodeJSONObject(args)
	if !ok {
		return "args=<unparsed>"
	}
	names := make([]string, 0, len(obj))
	for k := range obj {
		names = append(names, safeToken(k))
	}
	if len(names) == 0 {
		return "args={}"
	}
	sort.Strings(names)
	if len(names) > auditMaxFields {
		names = names[:auditMaxFields]
	}
	return "args=" + strings.Join(names, ",")
}

// responseID finds the resource id in a JSON response: top-level "id", or
// the "id" of a one-level nested object ({"server":{"id":...}}).
func responseID(body []byte) string {
	obj, ok := decodeJSONObject(body)
	if !ok {
		return ""
	}
	if id := stringField(obj["id"]); id != "" {
		return id
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var nested map[string]json.RawMessage
		if json.Unmarshal(obj[k], &nested) == nil {
			if id := stringField(nested["id"]); id != "" {
				return id
			}
		}
	}
	return ""
}

func stringField(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// safeToken keeps identifiers and field names that look like identifiers;
// anything else (user-controlled free text) is replaced, so the summary can
// never carry an email, a secret or an injection payload.
func safeToken(v string) string {
	if auditToken.MatchString(v) {
		return v
	}
	if v == "" {
		return "-"
	}
	return "?"
}

// auditRecorder makes audit writes observable: a failed write is logged at
// Error with the request id and counted, never silently dropped. Writes stay
// best-effort — the request that triggered them is not failed.
type auditRecorder struct {
	storage.AuditStore
	log     interface{ Error(msg string, args ...any) }
	metrics *telemetry.Metrics
}

func (a auditRecorder) RecordToolAudit(ctx context.Context, entry storage.ToolAuditLog) error {
	err := a.AuditStore.RecordToolAudit(ctx, entry)
	if err != nil {
		a.metrics.AuditWriteFailed()
		a.log.Error("audit write failed",
			"request_id", reqid.From(ctx),
			"caller_type", entry.CallerType, "tool", entry.ToolName, "action", entry.Action,
			"status", entry.Status, "err", err)
	}
	return err
}

// auditTarget lets an unauthenticated handler (password reset) name the
// account it acted on, so the audit row is attributable.
type auditTarget struct{ userID string }

type auditTargetKey struct{}

func setAuditTarget(r *http.Request, userID string) {
	if t, ok := r.Context().Value(auditTargetKey{}).(*auditTarget); ok {
		t.userID = userID
	}
}

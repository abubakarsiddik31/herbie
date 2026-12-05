// Package mcptest is a fake MCP server (streamable HTTP, JSON-RPC) used to
// test Herbie's MCP client against every capability it supports. It speaks
// both the legacy initialize handshake and the stateless 2026-07-28
// revision, which is the one golem's elicitation support requires.
package mcptest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Server is the fake. Construct with New; mutate fields before use.
type Server struct {
	// Modern selects the stateless 2026-07-28 revision (required for
	// elicitation); otherwise the legacy initialize handshake is served.
	Modern bool
	// Token, when set, must be presented as "Authorization: Bearer <Token>".
	// Change it at any time to simulate expiry/rotation.
	Token string

	mu       sync.Mutex
	requests []Request
	*httptest.Server
}

// Request is one recorded JSON-RPC call.
type Request struct {
	Method string
	Auth   string
	Params json.RawMessage
}

// New starts a fake server that is closed with the test.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// SetToken swaps the accepted bearer token.
func (s *Server) SetToken(tok string) { s.mu.Lock(); s.Token = tok; s.mu.Unlock() }

// Requests returns a snapshot of recorded calls.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Count returns how many requests used method.
func (s *Server) Count(method string) int {
	n := 0
	for _, r := range s.Requests() {
		if r.Method == method {
			n++
		}
	}
	return n
}

type rpcIn struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func reply(id json.RawMessage, result string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, id, result)
}

func rpcErr(id json.RawMessage, code int, msg string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":%q}}`, id, code, msg)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var in rpcIn
	_ = json.Unmarshal(body, &in)

	s.mu.Lock()
	tok := s.Token
	s.requests = append(s.requests, Request{Method: in.Method, Auth: r.Header.Get("Authorization"), Params: in.Params})
	s.mu.Unlock()

	if tok != "" && r.Header.Get("Authorization") != "Bearer "+tok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="fake", error="invalid_token", scope="mcp:read mcp:write", error_description="token expired"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if len(in.ID) == 0 { // notification
		w.WriteHeader(http.StatusAccepted)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	write := func(s string) { _, _ = io.WriteString(w, s) }

	switch in.Method {
	case "server/discover":
		if !s.Modern {
			write(rpcErr(in.ID, -32601, "method not found"))
			return
		}
		write(reply(in.ID, `{"resultType":"complete","supportedVersions":["2026-07-28"],"capabilities":{"tools":{}},"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"fake-modern","version":"1"}}}`))
	case "initialize":
		write(reply(in.ID, `{"protocolVersion":"2025-06-18","capabilities":{"tools":{},"resources":{},"prompts":{}},"serverInfo":{"name":"fake-legacy","version":"1"}}`))
	case "tools/list":
		write(reply(in.ID, `{"tools":[
{"name":"read_note","description":"Read a note","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},
{"name":"delete_note","description":"Delete a note","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false,"destructiveHint":true}},
{"name":"append_note","description":"Append to a note","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false,"destructiveHint":false}},
{"name":"plain","description":"No annotations","inputSchema":{"type":"object"}},
{"name":"slow","description":"Reports progress","inputSchema":{"type":"object"}},
{"name":"ask","description":"Needs elicitation","inputSchema":{"type":"object"}}]}`))
	case "tools/call":
		s.toolsCall(w, in)
	case "resources/list":
		write(reply(in.ID, `{"resources":[{"uri":"note://a","name":"a","mimeType":"text/plain","description":"Note A"}]}`))
	case "resources/templates/list":
		write(reply(in.ID, `{"resourceTemplates":[{"uriTemplate":"note://{id}","name":"note"}]}`))
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(in.Params, &p)
		if p.URI != "note://a" {
			write(rpcErr(in.ID, -32002, "resource not found"))
			return
		}
		write(reply(in.ID, `{"contents":[{"uri":"note://a","mimeType":"text/plain","text":"hello from note a"}]}`))
	case "prompts/list":
		write(reply(in.ID, `{"prompts":[{"name":"summarize","description":"Summarize a note","arguments":[{"name":"note","required":true}]}]}`))
	case "prompts/get":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		_ = json.Unmarshal(in.Params, &p)
		if p.Name != "summarize" {
			write(rpcErr(in.ID, -32602, "unknown prompt"))
			return
		}
		text, _ := json.Marshal("Please summarize " + p.Arguments["note"])
		write(reply(in.ID, `{"description":"Summarize","messages":[{"role":"user","content":{"type":"text","text":`+string(text)+`}}]}`))
	default:
		write(rpcErr(in.ID, -32601, "method not found: "+in.Method))
	}
}

func (s *Server) toolsCall(w http.ResponseWriter, in rpcIn) {
	var p struct {
		Name string `json:"name"`
		Meta struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
		InputResponses map[string]json.RawMessage `json:"inputResponses"`
	}
	_ = json.Unmarshal(in.Params, &p)
	text := func(t string) string {
		b, _ := json.Marshal(t)
		return reply(in.ID, `{"content":[{"type":"text","text":`+string(b)+`}]}`)
	}
	switch p.Name {
	case "slow":
		if len(p.Meta.ProgressToken) == 0 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, text("done (no progress requested)"))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i, msg := range []string{"fetching", "parsing"} {
			note := fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":%s,"progress":%d,"total":3,"message":%q}}`, p.Meta.ProgressToken, i+1, msg)
			fmt.Fprintf(w, "data: %s\n\n", note)
		}
		fmt.Fprintf(w, "data: %s\n\n", text("done"))
	case "ask":
		if !s.Modern {
			_, _ = io.WriteString(w, text("elicitation unsupported on legacy"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(p.InputResponses) == 0 {
			_, _ = io.WriteString(w, reply(in.ID, `{"resultType":"input_required","inputRequests":{"q":{"method":"elicitation/create","params":{"message":"Which note?","mode":"form","requestedSchema":{"type":"object","properties":{"id":{"type":"string"}}}}}},"requestState":"st"}`))
			return
		}
		var ans struct {
			Action  string          `json:"action"`
			Content json.RawMessage `json:"content"`
		}
		_ = json.Unmarshal(p.InputResponses["q"], &ans)
		_, _ = io.WriteString(w, text("elicitation "+ans.Action+" "+strings.TrimSpace(string(ans.Content))))
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, text("ran "+p.Name))
	}
}

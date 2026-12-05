package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	gmcp "github.com/abubakarsiddik31/golem/mcp"
)

// Re-exported golem MCP types so callers need no second import.
type (
	Progress          = gmcp.Progress
	Resource          = gmcp.Resource
	ResourceTemplate  = gmcp.ResourceTemplate
	ResourceContent   = gmcp.ResourceContent
	Prompt            = gmcp.Prompt
	PromptResult      = gmcp.PromptResult
	Elicitation       = gmcp.Elicitation
	ElicitationResult = gmcp.ElicitationResult
	Challenge         = gmcp.Challenge
	AuthError         = gmcp.AuthError
)

// Elicitation response actions and modes.
const (
	ElicitationAccept   = gmcp.ElicitationAccept
	ElicitationDecline  = gmcp.ElicitationDecline
	ElicitationCancel   = gmcp.ElicitationCancel
	ElicitationModeForm = gmcp.ElicitationModeForm
	ElicitationModeURL  = gmcp.ElicitationModeURL
)

// ElicitationHandler answers a server's request for user input.
type ElicitationHandler func(context.Context, Elicitation) (ElicitationResult, error)

// ReauthFunc is called once when the server answers 401/403. It returns the
// headers to retry with (typically a refreshed token read from storage). A
// nil map or an error means re-authentication is not possible and the
// original *AuthError is returned to the caller.
type ReauthFunc func(ctx context.Context, challenge Challenge) (map[string]string, error)

// Client talks to one external MCP server through golem's MCP client
// (streamable HTTP, legacy and 2026-07-28 stateless revisions). The
// connection is established lazily and reused; the *http.Client supplied by
// the caller is the only network path, so the SSRF-safe dialer applies to
// every request.
type Client struct {
	URL        string
	HTTPClient *http.Client
	Headers    map[string]string
	// Reauth, when set, gets one chance to repair an auth challenge.
	Reauth ReauthFunc
	// Elicit, when set, is installed as the elicitation handler.
	Elicit ElicitationHandler

	mu    sync.Mutex // serialises calls so per-call progress handlers do not mix
	inner *gmcp.Client
}

func NewClient(endpoint string, httpClient *http.Client, headers map[string]string) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{URL: endpoint, HTTPClient: httpClient, Headers: headers}
}

func (c *Client) header() http.Header {
	h := http.Header{}
	for k, v := range c.Headers {
		// "token" is Herbie's internal alias for the bearer token, not a
		// wire header.
		if strings.EqualFold(k, "token") {
			continue
		}
		h.Set(k, v)
	}
	return h
}

// connect returns an initialized inner client. Caller holds c.mu.
func (c *Client) connect(ctx context.Context) (*gmcp.Client, error) {
	if c.inner != nil {
		return c.inner, nil
	}
	tr, err := gmcp.NewHTTP(gmcp.HTTPConfig{URL: c.URL, HTTPClient: c.HTTPClient, Header: c.header()})
	if err != nil {
		return nil, err
	}
	in := gmcp.NewClient(tr)
	if c.Elicit != nil {
		in.OnElicitation(c.Elicit)
	}
	if err := in.Initialize(ctx); err != nil {
		_ = in.Close()
		return nil, err
	}
	c.inner = in
	return in, nil
}

func (c *Client) reset() {
	if c.inner != nil {
		_ = c.inner.Close()
		c.inner = nil
	}
}

// Close releases the underlying connection.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reset()
	return nil
}

// AsAuthError extracts the auth challenge from err, if it is one.
func AsAuthError(err error) (*AuthError, bool) {
	var ae *AuthError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

// DefaultOpTimeout bounds every operation so a server that accepts the
// request but never answers cannot hang a handler or a chat run.
const DefaultOpTimeout = 30 * time.Second

// do runs op against a connected client. On an auth challenge it asks the
// Reauth hook for fresh headers and retries exactly once.
func do[T any](c *Client, ctx context.Context, op func(context.Context, *gmcp.Client) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, DefaultOpTimeout)
	defer cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	for attempt := 0; ; attempt++ {
		in, err := c.connect(ctx)
		var out T
		if err == nil {
			out, err = op(ctx, in)
		}
		if err == nil {
			return out, nil
		}
		ae, ok := AsAuthError(err)
		if !ok || attempt > 0 || c.Reauth == nil {
			return zero, err
		}
		hdr, rerr := c.Reauth(ctx, ae.Challenge)
		if rerr != nil || hdr == nil {
			return zero, err
		}
		c.Headers = hdr
		c.reset()
	}
}

func toTool(t gmcp.ToolInfo) Tool {
	out := Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema}
	a := t.Annotations
	if a.Title != "" || a.ReadOnlyHint != nil || a.DestructiveHint != nil || a.IdempotentHint != nil || a.OpenWorldHint != nil {
		out.Annotations = &ToolAnnotations{Title: a.Title, ReadOnlyHint: a.ReadOnlyHint,
			DestructiveHint: a.DestructiveHint, IdempotentHint: a.IdempotentHint, OpenWorldHint: a.OpenWorldHint}
	}
	return out
}

// ListTools queries the MCP server for advertised tools (all pages).
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	infos, err := do(c, ctx, func(ctx context.Context, in *gmcp.Client) ([]gmcp.ToolInfo, error) { return in.ListTools(ctx) })
	if err != nil {
		return nil, err
	}
	tools := make([]Tool, 0, len(infos))
	for _, i := range infos {
		tools = append(tools, toTool(i))
	}
	return tools, nil
}

// CallTool executes a tool, discarding progress updates.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	return c.CallToolProgress(ctx, name, args, nil)
}

// CallToolProgress executes a tool and reports the server's progress
// notifications to onProgress (which must be quick and must not call back
// into the client).
func (c *Client) CallToolProgress(ctx context.Context, name string, args json.RawMessage, onProgress func(Progress)) (string, error) {
	res, err := do(c, ctx, func(ctx context.Context, in *gmcp.Client) (gmcp.CallResult, error) {
		in.OnProgress(onProgress)
		defer in.OnProgress(nil)
		return in.CallTool(ctx, name, args)
	})
	if err != nil {
		return "", err
	}
	if res.IsError {
		msg := res.Text()
		if msg == "" {
			msg = "MCP tool execution error"
		}
		return "", fmt.Errorf("%s", msg)
	}
	return res.Text(), nil
}

// ListResources lists the server's resources.
func (c *Client) ListResources(ctx context.Context) ([]Resource, error) {
	return do(c, ctx, func(ctx context.Context, in *gmcp.Client) ([]Resource, error) { return in.ListResources(ctx) })
}

// ListResourceTemplates lists the server's parameterised resources.
func (c *Client) ListResourceTemplates(ctx context.Context) ([]ResourceTemplate, error) {
	return do(c, ctx, func(ctx context.Context, in *gmcp.Client) ([]ResourceTemplate, error) {
		return in.ListResourceTemplates(ctx)
	})
}

// ReadResource reads one resource by URI.
func (c *Client) ReadResource(ctx context.Context, uri string) ([]ResourceContent, error) {
	return do(c, ctx, func(ctx context.Context, in *gmcp.Client) ([]ResourceContent, error) {
		return in.ReadResource(ctx, uri)
	})
}

// ListPrompts lists the server's prompt templates.
func (c *Client) ListPrompts(ctx context.Context) ([]Prompt, error) {
	return do(c, ctx, func(ctx context.Context, in *gmcp.Client) ([]Prompt, error) { return in.ListPrompts(ctx) })
}

// GetPrompt renders one prompt template.
func (c *Client) GetPrompt(ctx context.Context, name string, args map[string]string) (PromptResult, error) {
	return do(c, ctx, func(ctx context.Context, in *gmcp.Client) (PromptResult, error) { return in.GetPrompt(ctx, name, args) })
}

// Discovery is everything a server offers, gathered best-effort: a
// capability the server does not implement (method not found) simply comes
// back empty and is named in Skipped rather than failing the discovery.
type Discovery struct {
	Tools     []Tool             `json:"tools"`
	Resources []Resource         `json:"resources"`
	Templates []ResourceTemplate `json:"resourceTemplates"`
	Prompts   []Prompt           `json:"prompts"`
	Skipped   []string           `json:"skipped,omitempty"`
}

// Discover lists tools, resources, templates and prompts. Tools failing
// (including auth challenges) fails the whole call; the optional
// capabilities degrade gracefully.
func (c *Client) Discover(ctx context.Context) (Discovery, error) {
	var d Discovery
	var err error
	if d.Tools, err = c.ListTools(ctx); err != nil {
		return d, err
	}
	skip := func(what string, err error) {
		if _, auth := AsAuthError(err); auth {
			return
		}
		d.Skipped = append(d.Skipped, what)
	}
	if d.Resources, err = c.ListResources(ctx); err != nil {
		skip("resources", err)
	}
	if d.Templates, err = c.ListResourceTemplates(ctx); err != nil {
		skip("resourceTemplates", err)
	}
	if d.Prompts, err = c.ListPrompts(ctx); err != nil {
		skip("prompts", err)
	}
	return d, nil
}

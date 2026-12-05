package connectors

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	GmailProvider = "gmail"
	GmailBaseURL  = "https://gmail.googleapis.com"
)

// GmailClient reads a user's mail (read-only scope).
type GmailClient struct {
	BaseURL string
	HTTP    *http.Client
	Token   TokenFunc
}

// MailSummary is one message as listed.
type MailSummary struct {
	ID       string `json:"id"`
	ThreadID string `json:"threadId"`
	From     string `json:"from"`
	Subject  string `json:"subject"`
	Date     string `json:"date"`
	Snippet  string `json:"snippet"`
}

// MailMessage is a message with its text body.
type MailMessage struct {
	MailSummary
	To   string `json:"to"`
	Body string `json:"body"`
}

func (c *GmailClient) base() string {
	if c.BaseURL == "" {
		return GmailBaseURL
	}
	return strings.TrimRight(c.BaseURL, "/")
}

type gmailPart struct {
	MimeType string `json:"mimeType"`
	Body     struct {
		Data string `json:"data"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

type gmailMessage struct {
	ID       string `json:"id"`
	ThreadID string `json:"threadId"`
	Snippet  string `json:"snippet"`
	Payload  struct {
		Headers []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"headers"`
		gmailPart
	} `json:"payload"`
}

func (m gmailMessage) header(name string) string {
	for _, h := range m.Payload.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

func (m gmailMessage) summary() MailSummary {
	return MailSummary{ID: m.ID, ThreadID: m.ThreadID, From: m.header("From"), Subject: m.header("Subject"), Date: m.header("Date"), Snippet: m.Snippet}
}

func decodeGmailData(s string) string {
	b, err := base64.URLEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			return ""
		}
	}
	return string(b)
}

// bodyText prefers the first text/plain part and falls back to flattened HTML.
func bodyText(p gmailPart) string {
	var plain, html string
	var walk func(gmailPart)
	walk = func(p gmailPart) {
		switch {
		case p.MimeType == "text/plain" && plain == "":
			plain = decodeGmailData(p.Body.Data)
		case p.MimeType == "text/html" && html == "":
			html = decodeGmailData(p.Body.Data)
		}
		for _, c := range p.Parts {
			walk(c)
		}
	}
	walk(p)
	if strings.TrimSpace(plain) != "" {
		return strings.TrimSpace(plain)
	}
	return htmlToText(html)
}

func (c *GmailClient) get(ctx context.Context, tok, id, format string, headers ...string) (gmailMessage, error) {
	v := url.Values{"format": {format}}
	for _, h := range headers {
		v.Add("metadataHeaders", h)
	}
	body, err := doJSON(ctx, c.HTTP, http.MethodGet, c.base()+"/gmail/v1/users/me/messages/"+url.PathEscape(id)+"?"+v.Encode(), tok, nil, "", nil)
	if err != nil {
		return gmailMessage{}, err
	}
	var m gmailMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return gmailMessage{}, fmt.Errorf("decode gmail message: %w", err)
	}
	return m, nil
}

// Search lists messages matching a Gmail query (empty = the inbox), newest first.
func (c *GmailClient) Search(ctx context.Context, query string, limit int) ([]MailSummary, error) {
	tok, err := token(ctx, c.Token)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 25 {
		limit = 10
	}
	v := url.Values{"maxResults": {fmt.Sprint(limit)}}
	if q := strings.TrimSpace(query); q != "" {
		v.Set("q", q)
	} else {
		v.Set("labelIds", "INBOX")
	}
	body, err := doJSON(ctx, c.HTTP, http.MethodGet, c.base()+"/gmail/v1/users/me/messages?"+v.Encode(), tok, nil, "", nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("decode gmail list: %w", err)
	}
	out := make([]MailSummary, 0, len(list.Messages))
	for _, m := range list.Messages {
		full, err := c.get(ctx, tok, m.ID, "metadata", "From", "Subject", "Date")
		if err != nil {
			return nil, err
		}
		out = append(out, full.summary())
	}
	return out, nil
}

// Read loads one message with its text body.
func (c *GmailClient) Read(ctx context.Context, id string) (MailMessage, error) {
	tok, err := token(ctx, c.Token)
	if err != nil {
		return MailMessage{}, err
	}
	m, err := c.get(ctx, tok, id, "full")
	if err != nil {
		return MailMessage{}, err
	}
	return MailMessage{MailSummary: m.summary(), To: m.header("To"), Body: bodyText(m.Payload.gmailPart)}, nil
}

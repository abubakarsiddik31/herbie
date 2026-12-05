package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	NotionBaseURL = "https://api.notion.com"
	notionVersion = "2022-06-28"
)

// NotionClient reads pages and databases shared with a Notion integration.
type NotionClient struct {
	BaseURL string
	HTTP    *http.Client
	Token   string
}

// NotionPage is one search hit.
type NotionPage struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	LastEdited string `json:"lastEdited"`
}

func (c *NotionClient) base() string {
	if c.BaseURL == "" {
		return NotionBaseURL
	}
	return strings.TrimRight(c.BaseURL, "/")
}

func (c *NotionClient) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	if strings.TrimSpace(c.Token) == "" {
		return nil, ErrNotConnected
	}
	var rd io.Reader
	var ct string
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
		ct = "application/json"
	}
	return doJSON(ctx, c.HTTP, method, c.base()+path, c.Token, rd, ct, map[string]string{"Notion-Version": notionVersion})
}

type notionRich []struct {
	PlainText string `json:"plain_text"`
}

func plainText(rich notionRich) string {
	var sb strings.Builder
	for _, r := range rich {
		sb.WriteString(r.PlainText)
	}
	return sb.String()
}

// Search returns pages and databases matching query, most recently edited
// first. An empty query lists the latest edits.
func (c *NotionClient) Search(ctx context.Context, query string, limit int) ([]NotionPage, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	payload := map[string]any{
		"page_size": limit,
		"sort":      map[string]string{"direction": "descending", "timestamp": "last_edited_time"},
	}
	if q := strings.TrimSpace(query); q != "" {
		payload["query"] = q
	}
	body, err := c.do(ctx, http.MethodPost, "/v1/search", payload)
	if err != nil {
		return nil, err
	}
	var res struct {
		Results []struct {
			ID         string     `json:"id"`
			Object     string     `json:"object"`
			URL        string     `json:"url"`
			LastEdited string     `json:"last_edited_time"`
			Title      notionRich `json:"title"`
			Properties map[string]struct {
				Type  string     `json:"type"`
				Title notionRich `json:"title"`
			} `json:"properties"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, fmt.Errorf("decode notion search: %w", err)
	}
	out := make([]NotionPage, 0, len(res.Results))
	for _, r := range res.Results {
		title := plainText(r.Title)
		if title == "" {
			for _, p := range r.Properties {
				if p.Type == "title" {
					title = plainText(p.Title)
					break
				}
			}
		}
		if title == "" {
			title = "(untitled)"
		}
		out = append(out, NotionPage{ID: r.ID, Kind: r.Object, Title: title, URL: r.URL, LastEdited: r.LastEdited})
	}
	return out, nil
}

// Recent returns hits edited after since.
func (c *NotionClient) Recent(ctx context.Context, since time.Time, limit int) ([]NotionPage, error) {
	all, err := c.Search(ctx, "", limit)
	if err != nil {
		return nil, err
	}
	var out []NotionPage
	for _, p := range all {
		if t, err := time.Parse(time.RFC3339, p.LastEdited); err == nil && t.After(since) {
			out = append(out, p)
		}
	}
	return out, nil
}

// ReadPage flattens a page's top-level blocks to text, up to maxBlocks.
func (c *NotionClient) ReadPage(ctx context.Context, id string, maxBlocks int) (string, error) {
	if maxBlocks <= 0 {
		maxBlocks = 200
	}
	var sb strings.Builder
	cursor, count := "", 0
	for count < maxBlocks {
		path := "/v1/blocks/" + url.PathEscape(id) + "/children?page_size=100"
		if cursor != "" {
			path += "&start_cursor=" + url.QueryEscape(cursor)
		}
		body, err := c.do(ctx, http.MethodGet, path, nil)
		if err != nil {
			return "", err
		}
		var res struct {
			Results []map[string]json.RawMessage `json:"results"`
			HasMore bool                         `json:"has_more"`
			Next    string                       `json:"next_cursor"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			return "", fmt.Errorf("decode notion blocks: %w", err)
		}
		for _, blk := range res.Results {
			if count >= maxBlocks {
				break
			}
			count++
			var typ string
			_ = json.Unmarshal(blk["type"], &typ)
			var inner struct {
				RichText notionRich `json:"rich_text"`
				Checked  bool       `json:"checked"`
			}
			_ = json.Unmarshal(blk[typ], &inner)
			text := plainText(inner.RichText)
			if text == "" {
				continue
			}
			switch typ {
			case "heading_1":
				text = "# " + text
			case "heading_2":
				text = "## " + text
			case "heading_3":
				text = "### " + text
			case "bulleted_list_item":
				text = "- " + text
			case "numbered_list_item":
				text = "1. " + text
			case "to_do":
				box := "[ ] "
				if inner.Checked {
					box = "[x] "
				}
				text = "- " + box + text
			case "quote":
				text = "> " + text
			}
			sb.WriteString(text + "\n")
		}
		if !res.HasMore || res.Next == "" {
			break
		}
		cursor = res.Next
	}
	return strings.TrimSpace(sb.String()), nil
}

package connectors

import (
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
	DriveProvider  = "google_drive"
	DriveBaseURL   = "https://www.googleapis.com"
	driveFields    = "files(id,name,mimeType,modifiedTime,webViewLink,size)"
	googleDoc      = "application/vnd.google-apps.document"
	googleSheet    = "application/vnd.google-apps.spreadsheet"
	googleSlides   = "application/vnd.google-apps.presentation"
	googleFolder   = "application/vnd.google-apps.folder"
	googleAppsMime = "application/vnd.google-apps."
)

// DriveClient reads a user's Google Drive.
type DriveClient struct {
	BaseURL string
	HTTP    *http.Client
	Token   TokenFunc
}

// DriveFile is one Drive item as listed.
type DriveFile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MimeType     string `json:"mimeType"`
	ModifiedTime string `json:"modifiedTime"`
	WebViewLink  string `json:"webViewLink"`
	Size         string `json:"size,omitempty"`
}

// DriveContent is a file's bytes ready for the document corpus.
type DriveContent struct {
	Filename string
	Mime     string
	Data     []byte
}

func (c *DriveClient) base() string {
	if c.BaseURL == "" {
		return DriveBaseURL
	}
	return strings.TrimRight(c.BaseURL, "/")
}

func driveQuoted(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func (c *DriveClient) list(ctx context.Context, q, orderBy string, limit int) ([]DriveFile, error) {
	tok, err := token(ctx, c.Token)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	v := url.Values{
		"q":                         {q + " and trashed=false and mimeType != '" + googleFolder + "'"},
		"pageSize":                  {fmt.Sprint(limit)},
		"fields":                    {driveFields},
		"orderBy":                   {orderBy},
		"supportsAllDrives":         {"true"},
		"includeItemsFromAllDrives": {"true"},
	}
	body, err := doJSON(ctx, c.HTTP, http.MethodGet, c.base()+"/drive/v3/files?"+v.Encode(), tok, nil, "", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Files []DriveFile `json:"files"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode drive response: %w", err)
	}
	return out.Files, nil
}

// Search finds files whose name or content matches query. An empty query
// lists the most recently modified files.
func (c *DriveClient) Search(ctx context.Context, query string, limit int) ([]DriveFile, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return c.list(ctx, "name != ''", "modifiedTime desc", limit)
	}
	lit := driveQuoted(query)
	return c.list(ctx, "(name contains "+lit+" or fullText contains "+lit+")", "modifiedTime desc", limit)
}

// Recent lists files modified after since, newest first.
func (c *DriveClient) Recent(ctx context.Context, since time.Time, limit int) ([]DriveFile, error) {
	return c.list(ctx, "modifiedTime > "+driveQuoted(since.UTC().Format(time.RFC3339)), "modifiedTime desc", limit)
}

// Meta loads one file's metadata.
func (c *DriveClient) Meta(ctx context.Context, id string) (DriveFile, error) {
	tok, err := token(ctx, c.Token)
	if err != nil {
		return DriveFile{}, err
	}
	v := url.Values{"fields": {"id,name,mimeType,modifiedTime,webViewLink,size"}, "supportsAllDrives": {"true"}}
	body, err := doJSON(ctx, c.HTTP, http.MethodGet, c.base()+"/drive/v3/files/"+url.PathEscape(id)+"?"+v.Encode(), tok, nil, "", nil)
	if err != nil {
		return DriveFile{}, err
	}
	var f DriveFile
	if err := json.Unmarshal(body, &f); err != nil {
		return DriveFile{}, fmt.Errorf("decode drive file: %w", err)
	}
	return f, nil
}

// Fetch downloads a file, exporting Google-native formats to text. Content
// larger than maxBytes yields ErrTooLarge; formats with no text rendition
// (folders, forms, drawings) yield ErrUnsupported.
func (c *DriveClient) Fetch(ctx context.Context, f DriveFile, maxBytes int64) (DriveContent, error) {
	tok, err := token(ctx, c.Token)
	if err != nil {
		return DriveContent{}, err
	}
	var endpoint, ext, mime string
	switch {
	case f.MimeType == googleDoc:
		endpoint = c.base() + "/drive/v3/files/" + url.PathEscape(f.ID) + "/export?mimeType=" + url.QueryEscape("text/plain")
		ext, mime = ".txt", "text/plain"
	case f.MimeType == googleSheet:
		endpoint = c.base() + "/drive/v3/files/" + url.PathEscape(f.ID) + "/export?mimeType=" + url.QueryEscape("text/csv")
		ext, mime = ".csv", "text/csv"
	case f.MimeType == googleSlides:
		endpoint = c.base() + "/drive/v3/files/" + url.PathEscape(f.ID) + "/export?mimeType=" + url.QueryEscape("text/plain")
		ext, mime = ".txt", "text/plain"
	case strings.HasPrefix(f.MimeType, googleAppsMime):
		return DriveContent{}, ErrUnsupported
	default:
		endpoint = c.base() + "/drive/v3/files/" + url.PathEscape(f.ID) + "?alt=media&supportsAllDrives=true"
		mime = f.MimeType
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return DriveContent{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := httpClient(c.HTTP).Do(req)
	if err != nil {
		return DriveContent{}, fmt.Errorf("request failed: %w", unwrapURLError(err))
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return DriveContent{}, ErrAuthExpired
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusBadRequest:
		return DriveContent{}, ErrUnsupported
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return DriveContent{}, fmt.Errorf("provider returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return DriveContent{}, err
	}
	if int64(len(data)) > maxBytes {
		return DriveContent{}, ErrTooLarge
	}
	name := strings.TrimSpace(f.Name)
	if name == "" {
		name = f.ID
	}
	if ext != "" && !strings.HasSuffix(strings.ToLower(name), ext) {
		name += ext
	}
	return DriveContent{Filename: name, Mime: mime, Data: data}, nil
}

// IsTextMime reports whether a fetched file can be shown to the model as text.
func IsTextMime(mime string) bool {
	return strings.HasPrefix(mime, "text/") || mime == "application/json" || mime == "application/xml" || mime == "application/x-yaml"
}

package connectors

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Digest source names.
const (
	SourceDrive  = "drive"
	SourceGmail  = "gmail"
	SourceNotion = "notion"
)

// DigestSourceNames lists every source a digest can read, in display order.
var DigestSourceNames = []string{SourceDrive, SourceGmail, SourceNotion}

// DigestSources are the clients a digest may read; a nil client means that
// connector is not linked and its section is reported as skipped.
type DigestSources struct {
	Drive  *DriveClient
	Gmail  *GmailClient
	Notion *NotionClient
}

const digestItemLimit = 15

// NormalizeSources keeps known, distinct source names in display order.
func NormalizeSources(in []string) []string {
	want := map[string]bool{}
	for _, s := range in {
		want[strings.ToLower(strings.TrimSpace(s))] = true
	}
	var out []string
	for _, n := range DigestSourceNames {
		if want[n] {
			out = append(out, n)
		}
	}
	return out
}

// BuildDigest renders the raw activity since the cutoff as markdown the model
// turns into a briefing. Each source fails independently: an unlinked or
// erroring connector yields a one-line note instead of aborting the digest.
func BuildDigest(ctx context.Context, src DigestSources, include []string, since time.Time) string {
	include = NormalizeSources(include)
	if len(include) == 0 {
		include = DigestSourceNames
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Activity since %s (UTC)\n", since.UTC().Format("2006-01-02 15:04"))
	for _, name := range include {
		sb.WriteString("\n")
		switch name {
		case SourceDrive:
			sb.WriteString(driveSection(ctx, src.Drive, since))
		case SourceGmail:
			sb.WriteString(gmailSection(ctx, src.Gmail, since))
		case SourceNotion:
			sb.WriteString(notionSection(ctx, src.Notion, since))
		}
	}
	return strings.TrimSpace(sb.String())
}

func sectionNote(title string, err error) string {
	switch {
	case errors.Is(err, ErrNotConnected):
		return "## " + title + "\nNot connected — skipped.\n"
	case errors.Is(err, ErrAuthExpired):
		return "## " + title + "\nAuthorization expired — reconnect to include it.\n"
	}
	return "## " + title + "\nCould not be read right now — skipped.\n"
}

func oneLine(s string, n int) string {
	return Truncate(strings.Join(strings.Fields(s), " "), n)
}

func driveSection(ctx context.Context, c *DriveClient, since time.Time) string {
	const title = "Google Drive"
	if c == nil {
		return sectionNote(title, ErrNotConnected)
	}
	files, err := c.Recent(ctx, since, digestItemLimit)
	if err != nil {
		return sectionNote(title, err)
	}
	if len(files) == 0 {
		return "## " + title + "\nNo files changed.\n"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "## %s (%d changed)\n", title, len(files))
	for _, f := range files {
		fmt.Fprintf(&sb, "- %s (modified %s) %s\n", oneLine(f.Name, 120), f.ModifiedTime, f.WebViewLink)
	}
	return sb.String()
}

func gmailSection(ctx context.Context, c *GmailClient, since time.Time) string {
	const title = "Gmail"
	if c == nil {
		return sectionNote(title, ErrNotConnected)
	}
	msgs, err := c.Search(ctx, fmt.Sprintf("in:inbox after:%d", since.Unix()), digestItemLimit)
	if err != nil {
		return sectionNote(title, err)
	}
	if len(msgs) == 0 {
		return "## " + title + "\nNo new mail.\n"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "## %s (%d new)\n", title, len(msgs))
	for _, m := range msgs {
		fmt.Fprintf(&sb, "- From %s — %s: %s\n", oneLine(m.From, 80), oneLine(m.Subject, 120), oneLine(m.Snippet, 160))
	}
	return sb.String()
}

func notionSection(ctx context.Context, c *NotionClient, since time.Time) string {
	const title = "Notion"
	if c == nil {
		return sectionNote(title, ErrNotConnected)
	}
	pages, err := c.Recent(ctx, since, digestItemLimit)
	if err != nil {
		return sectionNote(title, err)
	}
	if len(pages) == 0 {
		return "## " + title + "\nNo pages edited.\n"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "## %s (%d edited)\n", title, len(pages))
	for _, p := range pages {
		fmt.Fprintf(&sb, "- %s (edited %s) %s\n", oneLine(p.Title, 120), p.LastEdited, p.URL)
	}
	return sb.String()
}

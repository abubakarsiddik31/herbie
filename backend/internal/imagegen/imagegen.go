// Package imagegen holds the image providers behind the generate_image and
// edit_image tools and the gallery API. A provider turns a prompt (and an
// optional source image) into encoded images; the OpenAI and Gemini
// implementations speak the vendors' HTTP APIs directly so tests can point
// them at fake servers.
package imagegen

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
)

// Provider names, matching the chat provider names.
const (
	ProviderOpenAI = "openai"
	ProviderGemini = "gemini"
)

// Sizes a caller may ask for. Providers map them to their own parameters.
const (
	SizeAuto      = "auto"
	SizeSquare    = "square"
	SizeLandscape = "landscape"
	SizePortrait  = "portrait"
)

// Source is the image an edit starts from.
type Source struct {
	Data      []byte
	MediaType string
}

// Request is one generation or edit call. Source is nil for a fresh image.
type Request struct {
	Prompt string
	Size   string
	Count  int
	Source *Source
}

// Image is one encoded result.
type Image struct {
	Data          []byte
	MediaType     string
	RevisedPrompt string
}

// Provider produces images. Implementations must not retain Request.Source.
type Provider interface {
	Name() string
	Model() string
	Generate(ctx context.Context, req Request) ([]Image, error)
	// CostMicros prices n images in micro-USD for the ledger.
	CostMicros(n int) int64
}

var (
	// ErrProvider wraps an upstream failure; the message never carries
	// credentials or response bodies.
	ErrProvider = errors.New("image provider error")
	// ErrRejected marks a request the provider refused on content or
	// parameter grounds; the model may adjust the prompt and retry.
	ErrRejected = errors.New("image request rejected")
	// ErrUnavailable means no provider (or not the named one) can serve the
	// request with the current keys.
	ErrUnavailable = errors.New("image provider unavailable")
)

// Config configures the image feature. Provider credentials are not part of
// it: they come from the chat provider keys (environment, admin, BYOK).
type Config struct {
	// Disabled turns the feature off even when keys are present.
	Disabled bool
	// Default names the preferred provider; empty picks the first available.
	Default string

	OpenAIModel string
	GeminiModel string

	// Prices per generated image in USD, used for the usage ledger.
	OpenAIUSDPerImage float64
	GeminiUSDPerImage float64

	// MaxPerCall caps images per tool or API call.
	MaxPerCall int
	// MaxBytes caps one encoded image (and one edit source).
	MaxBytes int64
	// RequireApproval gates the chat tools behind user approval.
	RequireApproval bool
}

// Keys are the provider credentials one request resolves to.
type Keys struct {
	OpenAI        string
	OpenAIBaseURL string
	Gemini        string
	GeminiBaseURL string
}

// Providers builds the providers the keys enable, in preference order
// (Default first). A nil client gets a sane timeout.
func (c Config) Providers(keys Keys, client *http.Client) []Provider {
	if c.Disabled {
		return nil
	}
	var out []Provider
	if strings.TrimSpace(keys.OpenAI) != "" {
		out = append(out, NewOpenAI(OpenAIConfig{
			APIKey: keys.OpenAI, BaseURL: keys.OpenAIBaseURL, Model: c.OpenAIModel,
			USDPerImage: c.OpenAIUSDPerImage, MaxBytes: c.MaxBytes,
		}, client))
	}
	if strings.TrimSpace(keys.Gemini) != "" {
		out = append(out, NewGemini(GeminiConfig{
			APIKey: keys.Gemini, BaseURL: keys.GeminiBaseURL, Model: c.GeminiModel,
			USDPerImage: c.GeminiUSDPerImage, MaxBytes: c.MaxBytes,
		}, client))
	}
	if c.Default != "" {
		for i, p := range out {
			if p.Name() == c.Default && i > 0 {
				out[0], out[i] = out[i], out[0]
			}
		}
	}
	return out
}

// Pick returns the named provider, or the preferred one when name is empty.
func Pick(providers []Provider, name string) (Provider, error) {
	if len(providers) == 0 {
		return nil, fmt.Errorf("%w: none is configured", ErrUnavailable)
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return providers[0], nil
	}
	for _, p := range providers {
		if p.Name() == name {
			return p, nil
		}
	}
	return nil, fmt.Errorf("%w: %q is not configured", ErrUnavailable, name)
}

// NormalizeSize maps free-form size words onto the supported set.
func NormalizeSize(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SizeSquare, "1:1", "1024x1024":
		return SizeSquare
	case SizeLandscape, "wide", "16:9", "3:2", "1536x1024":
		return SizeLandscape
	case SizePortrait, "tall", "9:16", "2:3", "1024x1536":
		return SizePortrait
	}
	return SizeAuto
}

func usdMicros(usd float64, n int) int64 {
	return int64(math.Round(usd * float64(n) * 1e6))
}

// Ext is the file extension for an image media type.
func Ext(mediaType string) string {
	switch mediaType {
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	}
	return "png"
}

// SniffMediaType identifies the supported formats by magic bytes; ok is false
// for anything else.
func SniffMediaType(b []byte) (string, bool) {
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png", true
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg", true
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp", true
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "image/gif", true
	}
	return "", false
}

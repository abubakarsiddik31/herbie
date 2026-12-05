package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// GeminiConfig configures the Gemini image provider.
type GeminiConfig struct {
	APIKey      string
	BaseURL     string
	Model       string
	USDPerImage float64
	MaxBytes    int64
}

// Gemini calls generateContent on an image-capable model. A call returns one
// image, so a larger Count issues sequential calls.
type Gemini struct {
	cfg    GeminiConfig
	client *http.Client
}

// NewGemini builds the provider. A nil client gets a generous timeout.
func NewGemini(cfg GeminiConfig, client *http.Client) *Gemini {
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Minute}
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://generativelanguage.googleapis.com"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.Model == "" {
		cfg.Model = "gemini-2.5-flash-image"
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 20 << 20
	}
	return &Gemini{cfg: cfg, client: client}
}

func (g *Gemini) Name() string  { return ProviderGemini }
func (g *Gemini) Model() string { return g.cfg.Model }

func (g *Gemini) CostMicros(n int) int64 { return usdMicros(g.cfg.USDPerImage, n) }

type geminiPart struct {
	Text       string `json:"text,omitempty"`
	InlineData *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData,omitempty"`
}

func aspectRatio(size string) string {
	switch NormalizeSize(size) {
	case SizeLandscape:
		return "3:2"
	case SizePortrait:
		return "2:3"
	case SizeSquare:
		return "1:1"
	}
	return ""
}

func (g *Gemini) Generate(ctx context.Context, req Request) ([]Image, error) {
	if req.Count < 1 {
		req.Count = 1
	}
	var images []Image
	for i := 0; i < req.Count; i++ {
		img, err := g.one(ctx, req)
		if err != nil {
			if len(images) > 0 {
				return images, nil
			}
			return nil, err
		}
		images = append(images, img)
	}
	return images, nil
}

func (g *Gemini) one(ctx context.Context, req Request) (Image, error) {
	prompt := req.Prompt
	if ar := aspectRatio(req.Size); ar != "" && req.Source == nil {
		prompt += "\n\nAspect ratio: " + ar + "."
	}
	parts := []map[string]any{{"text": prompt}}
	if req.Source != nil {
		parts = append(parts, map[string]any{"inlineData": map[string]string{
			"mimeType": req.Source.MediaType,
			"data":     base64.StdEncoding.EncodeToString(req.Source.Data),
		}})
	}
	payload, err := json.Marshal(map[string]any{
		"contents":         []map[string]any{{"role": "user", "parts": parts}},
		"generationConfig": map[string]any{"responseModalities": []string{"TEXT", "IMAGE"}},
	})
	if err != nil {
		return Image{}, err
	}
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", g.cfg.BaseURL, url.PathEscape(g.cfg.Model))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Image{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-key", g.cfg.APIKey)
	resp, err := g.client.Do(httpReq)
	if err != nil {
		return Image{}, fmt.Errorf("%w: gemini request failed", ErrProvider)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, g.cfg.MaxBytes*2+(1<<20)))
	if resp.StatusCode/100 != 2 {
		return Image{}, statusError("gemini", resp.StatusCode)
	}
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []geminiPart `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Image{}, fmt.Errorf("%w: gemini returned an unreadable response", ErrProvider)
	}
	if out.PromptFeedback.BlockReason != "" {
		return Image{}, fmt.Errorf("%w: gemini blocked the prompt (%s)", ErrRejected, out.PromptFeedback.BlockReason)
	}
	var caption strings.Builder
	for _, c := range out.Candidates {
		for _, p := range c.Content.Parts {
			if p.InlineData != nil {
				data, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
				if err != nil || len(data) == 0 {
					continue
				}
				mt, ok := SniffMediaType(data)
				if !ok {
					continue
				}
				return Image{Data: data, MediaType: mt}, nil
			}
			caption.WriteString(p.Text)
		}
	}
	if strings.TrimSpace(caption.String()) != "" {
		return Image{}, fmt.Errorf("%w: gemini declined to produce an image", ErrRejected)
	}
	return Image{}, fmt.Errorf("%w: gemini returned no image", ErrProvider)
}

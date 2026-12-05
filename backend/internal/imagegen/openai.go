package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"
)

// OpenAIConfig configures the OpenAI images provider. It also speaks any
// server exposing the same /images endpoints.
type OpenAIConfig struct {
	APIKey      string
	BaseURL     string
	Model       string
	USDPerImage float64
	MaxBytes    int64
}

// OpenAI calls /images/generations and /images/edits.
type OpenAI struct {
	cfg    OpenAIConfig
	client *http.Client
}

// NewOpenAI builds the provider. A nil client gets a generous timeout, as
// image models are slow.
func NewOpenAI(cfg OpenAIConfig, client *http.Client) *OpenAI {
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Minute}
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.Model == "" {
		cfg.Model = "gpt-image-1"
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 20 << 20
	}
	return &OpenAI{cfg: cfg, client: client}
}

func (o *OpenAI) Name() string  { return ProviderOpenAI }
func (o *OpenAI) Model() string { return o.cfg.Model }

func (o *OpenAI) CostMicros(n int) int64 { return usdMicros(o.cfg.USDPerImage, n) }

func (o *OpenAI) wireSize(size string) string {
	dalle3 := strings.HasPrefix(o.cfg.Model, "dall-e-3")
	switch NormalizeSize(size) {
	case SizeLandscape:
		if dalle3 {
			return "1792x1024"
		}
		return "1536x1024"
	case SizePortrait:
		if dalle3 {
			return "1024x1792"
		}
		return "1024x1536"
	case SizeSquare:
		return "1024x1024"
	}
	return ""
}

func (o *OpenAI) legacyModel() bool { return strings.HasPrefix(o.cfg.Model, "dall-e") }

type openAIImageResponse struct {
	Data []struct {
		B64           string `json:"b64_json"`
		RevisedPrompt string `json:"revised_prompt"`
	} `json:"data"`
}

func (o *OpenAI) Generate(ctx context.Context, req Request) ([]Image, error) {
	if req.Count < 1 {
		req.Count = 1
	}
	if req.Source != nil {
		return o.edit(ctx, req)
	}
	body := map[string]any{"model": o.cfg.Model, "prompt": req.Prompt, "n": req.Count}
	if size := o.wireSize(req.Size); size != "" {
		body["size"] = size
	}
	if o.legacyModel() {
		body["response_format"] = "b64_json"
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.cfg.BaseURL+"/images/generations", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	return o.do(httpReq)
}

func (o *OpenAI) edit(ctx context.Context, req Request) ([]Image, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("model", o.cfg.Model)
	_ = mw.WriteField("prompt", req.Prompt)
	_ = mw.WriteField("n", fmt.Sprint(req.Count))
	if size := o.wireSize(req.Size); size != "" {
		_ = mw.WriteField("size", size)
	}
	if o.legacyModel() {
		_ = mw.WriteField("response_format", "b64_json")
	}
	field := "image[]"
	if o.legacyModel() {
		field = "image"
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename="source.%s"`, field, Ext(req.Source.MediaType)))
	h.Set("Content-Type", req.Source.MediaType)
	fw, err := mw.CreatePart(h)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(req.Source.Data); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.cfg.BaseURL+"/images/edits", &body)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())
	return o.do(httpReq)
}

func (o *OpenAI) do(req *http.Request) ([]Image, error) {
	req.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: openai request failed", ErrProvider)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, o.cfg.MaxBytes*8+(1<<20)))
	if resp.StatusCode/100 != 2 {
		return nil, statusError("openai", resp.StatusCode)
	}
	var out openAIImageResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: openai returned an unreadable response", ErrProvider)
	}
	images := make([]Image, 0, len(out.Data))
	for _, d := range out.Data {
		data, err := base64.StdEncoding.DecodeString(d.B64)
		if err != nil || len(data) == 0 {
			continue
		}
		mt, ok := SniffMediaType(data)
		if !ok {
			continue
		}
		images = append(images, Image{Data: data, MediaType: mt, RevisedPrompt: strings.TrimSpace(d.RevisedPrompt)})
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("%w: openai returned no image", ErrProvider)
	}
	return images, nil
}

// statusError maps an upstream status to a typed error without leaking the
// response body. 400 is the provider refusing the prompt or parameters.
func statusError(provider string, status int) error {
	if status == http.StatusBadRequest {
		return fmt.Errorf("%w: %s refused the prompt or parameters", ErrRejected, provider)
	}
	return fmt.Errorf("%w: %s status %d", ErrProvider, provider, status)
}

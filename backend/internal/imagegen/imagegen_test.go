package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), []byte("pixels")...)

func pngB64() string { return base64.StdEncoding.EncodeToString(pngBytes) }

func TestOpenAIGenerate(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" || r.URL.Path != "/v1/images/generations" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+pngB64()+`","revised_prompt":" a red fox "}]}`)
	}))
	defer srv.Close()
	o := NewOpenAI(OpenAIConfig{APIKey: "k", BaseURL: srv.URL + "/v1", USDPerImage: 0.04}, nil)
	imgs, err := o.Generate(context.Background(), Request{Prompt: "fox", Size: "wide", Count: 2})
	if err != nil || len(imgs) != 1 || imgs[0].MediaType != "image/png" || imgs[0].RevisedPrompt != "a red fox" {
		t.Fatalf("generate: %+v %v", imgs, err)
	}
	if got["model"] != "gpt-image-1" || got["size"] != "1536x1024" || got["n"] != float64(2) {
		t.Fatalf("body: %+v", got)
	}
	if _, ok := got["response_format"]; ok {
		t.Fatalf("gpt-image-1 must not send response_format: %+v", got)
	}
	if o.CostMicros(2) != 80000 || o.Name() != "openai" || o.Model() != "gpt-image-1" {
		t.Fatalf("cost/name: %d", o.CostMicros(2))
	}
}

func TestOpenAILegacyModelAsksForBase64(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+pngB64()+`"}]}`)
	}))
	defer srv.Close()
	o := NewOpenAI(OpenAIConfig{APIKey: "k", BaseURL: srv.URL, Model: "dall-e-3"}, nil)
	if _, err := o.Generate(context.Background(), Request{Prompt: "p", Size: "portrait"}); err != nil {
		t.Fatal(err)
	}
	if got["response_format"] != "b64_json" || got["size"] != "1024x1792" {
		t.Fatalf("body: %+v", got)
	}
}

func TestOpenAIEditSendsMultipartSource(t *testing.T) {
	var prompt, ctype string
	var file []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/edits" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		prompt = r.FormValue("prompt")
		fhs := r.MultipartForm.File["image[]"]
		if len(fhs) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ctype = fhs[0].Header.Get("Content-Type")
		f, _ := fhs[0].Open()
		file, _ = io.ReadAll(f)
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+pngB64()+`"}]}`)
	}))
	defer srv.Close()
	o := NewOpenAI(OpenAIConfig{APIKey: "k", BaseURL: srv.URL + "/v1"}, nil)
	imgs, err := o.Generate(context.Background(), Request{Prompt: "add a hat", Source: &Source{Data: pngBytes, MediaType: "image/png"}})
	if err != nil || len(imgs) != 1 {
		t.Fatalf("edit: %+v %v", imgs, err)
	}
	if prompt != "add a hat" || ctype != "image/png" || !bytes.Equal(file, pngBytes) {
		t.Fatalf("form: %q %q %d", prompt, ctype, len(file))
	}
}

func TestOpenAIErrorsDoNotLeakBodies(t *testing.T) {
	status := http.StatusBadRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"message":"sk-secret-key-value-1234567890 refused"}}`)
	}))
	defer srv.Close()
	o := NewOpenAI(OpenAIConfig{APIKey: "k", BaseURL: srv.URL}, nil)
	_, err := o.Generate(context.Background(), Request{Prompt: "p"})
	if !errors.Is(err, ErrRejected) || strings.Contains(err.Error(), "sk-secret") {
		t.Fatalf("400: %v", err)
	}
	status = http.StatusInternalServerError
	_, err = o.Generate(context.Background(), Request{Prompt: "p"})
	if !errors.Is(err, ErrProvider) || strings.Contains(err.Error(), "sk-secret") {
		t.Fatalf("500: %v", err)
	}
}

func TestOpenAIEmptyResponseIsProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"bm90IGFuIGltYWdl"}]}`)
	}))
	defer srv.Close()
	o := NewOpenAI(OpenAIConfig{APIKey: "k", BaseURL: srv.URL}, nil)
	if _, err := o.Generate(context.Background(), Request{Prompt: "p"}); !errors.Is(err, ErrProvider) {
		t.Fatalf("want provider error, got %v", err)
	}
}

func geminiServer(t *testing.T, body string, got *map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "g" || r.URL.Path != "/v1beta/models/gemini-2.5-flash-image:generateContent" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if got != nil {
			_ = json.NewDecoder(r.Body).Decode(got)
		}
		_, _ = io.WriteString(w, body)
	}))
}

func TestGeminiGenerateRepeatsPerImage(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"here"},{"inlineData":{"mimeType":"image/png","data":"`+pngB64()+`"}}]}}]}`)
	}))
	defer srv.Close()
	g := NewGemini(GeminiConfig{APIKey: "g", BaseURL: srv.URL, USDPerImage: 0.039}, nil)
	imgs, err := g.Generate(context.Background(), Request{Prompt: "cat", Count: 3})
	if err != nil || len(imgs) != 3 || calls != 3 {
		t.Fatalf("generate: %d imgs, %d calls, %v", len(imgs), calls, err)
	}
	if g.CostMicros(3) != 117000 {
		t.Fatalf("cost: %d", g.CostMicros(3))
	}
}

func TestGeminiEditIncludesSourceAndAspect(t *testing.T) {
	var got map[string]any
	srv := geminiServer(t, `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"`+pngB64()+`"}}]}}]}`, &got)
	defer srv.Close()
	g := NewGemini(GeminiConfig{APIKey: "g", BaseURL: srv.URL}, nil)
	if _, err := g.Generate(context.Background(), Request{Prompt: "brighter", Source: &Source{Data: pngBytes, MediaType: "image/png"}}); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	if !strings.Contains(string(raw), base64.StdEncoding.EncodeToString(pngBytes)) || !strings.Contains(string(raw), "brighter") {
		t.Fatalf("source missing from request: %s", raw)
	}
	var fresh map[string]any
	srv2 := geminiServer(t, `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"`+pngB64()+`"}}]}}]}`, &fresh)
	defer srv2.Close()
	g2 := NewGemini(GeminiConfig{APIKey: "g", BaseURL: srv2.URL}, nil)
	if _, err := g2.Generate(context.Background(), Request{Prompt: "dog", Size: "landscape"}); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(fresh)
	if !strings.Contains(string(raw), "Aspect ratio: 3:2") {
		t.Fatalf("aspect missing: %s", raw)
	}
}

func TestGeminiRefusalsAndBlocks(t *testing.T) {
	srv := geminiServer(t, `{"candidates":[{"content":{"parts":[{"text":"I cannot draw that"}]}}]}`, nil)
	defer srv.Close()
	g := NewGemini(GeminiConfig{APIKey: "g", BaseURL: srv.URL}, nil)
	if _, err := g.Generate(context.Background(), Request{Prompt: "x"}); !errors.Is(err, ErrRejected) {
		t.Fatalf("caption-only: %v", err)
	}
	blocked := geminiServer(t, `{"promptFeedback":{"blockReason":"SAFETY"}}`, nil)
	defer blocked.Close()
	g = NewGemini(GeminiConfig{APIKey: "g", BaseURL: blocked.URL}, nil)
	if _, err := g.Generate(context.Background(), Request{Prompt: "x"}); !errors.Is(err, ErrRejected) {
		t.Fatalf("blocked: %v", err)
	}
	empty := geminiServer(t, `{"candidates":[]}`, nil)
	defer empty.Close()
	g = NewGemini(GeminiConfig{APIKey: "g", BaseURL: empty.URL}, nil)
	if _, err := g.Generate(context.Background(), Request{Prompt: "x"}); !errors.Is(err, ErrProvider) {
		t.Fatalf("empty: %v", err)
	}
}

func TestProvidersFollowKeysAndDefault(t *testing.T) {
	cfg := Config{}
	if got := cfg.Providers(Keys{}, nil); len(got) != 0 {
		t.Fatalf("no keys: %d providers", len(got))
	}
	got := cfg.Providers(Keys{OpenAI: "o", Gemini: "g"}, nil)
	if len(got) != 2 || got[0].Name() != "openai" {
		t.Fatalf("both: %+v", got)
	}
	cfg.Default = "gemini"
	got = cfg.Providers(Keys{OpenAI: "o", Gemini: "g"}, nil)
	if got[0].Name() != "gemini" {
		t.Fatalf("default: %s", got[0].Name())
	}
	cfg.Default = "openai"
	got = cfg.Providers(Keys{Gemini: "g"}, nil)
	if len(got) != 1 || got[0].Name() != "gemini" {
		t.Fatalf("default without key falls back: %+v", got)
	}
	cfg.Disabled = true
	if got := cfg.Providers(Keys{OpenAI: "o"}, nil); len(got) != 0 {
		t.Fatal("disabled must yield none")
	}
}

func TestPick(t *testing.T) {
	ps := Config{}.Providers(Keys{OpenAI: "o", Gemini: "g"}, nil)
	if p, err := Pick(ps, ""); err != nil || p.Name() != "openai" {
		t.Fatalf("default: %v %v", p, err)
	}
	if p, err := Pick(ps, " Gemini "); err != nil || p.Name() != "gemini" {
		t.Fatalf("named: %v %v", p, err)
	}
	if _, err := Pick(ps, "stability"); err == nil {
		t.Fatal("unknown provider must fail")
	}
	if _, err := Pick(nil, ""); err == nil {
		t.Fatal("no providers must fail")
	}
}

func TestSizeAndSniff(t *testing.T) {
	for in, want := range map[string]string{"": SizeAuto, "Wide": SizeLandscape, "9:16": SizePortrait, "square": SizeSquare, "huge": SizeAuto} {
		if got := NormalizeSize(in); got != want {
			t.Errorf("NormalizeSize(%q) = %q, want %q", in, got, want)
		}
	}
	if mt, ok := SniffMediaType(pngBytes); !ok || mt != "image/png" {
		t.Fatal("png")
	}
	if mt, ok := SniffMediaType([]byte{0xFF, 0xD8, 0xFF, 0xE0}); !ok || mt != "image/jpeg" {
		t.Fatal("jpeg")
	}
	if mt, ok := SniffMediaType([]byte("RIFF\x00\x00\x00\x00WEBPVP8 ")); !ok || mt != "image/webp" {
		t.Fatal("webp")
	}
	if _, ok := SniffMediaType([]byte("<svg/>")); ok {
		t.Fatal("svg must not sniff")
	}
	if Ext("image/jpeg") != "jpg" || Ext("image/png") != "png" || Ext("image/webp") != "webp" {
		t.Fatal("ext")
	}
}

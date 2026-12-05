package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// OpenAI calls the /audio/transcriptions and /audio/speech endpoints.
type OpenAI struct {
	cfg    Config
	client *http.Client
}

// NewOpenAI builds the provider. A nil client gets a sane timeout.
func NewOpenAI(cfg Config, client *http.Client) *OpenAI {
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &OpenAI{cfg: cfg, client: client}
}

// STT returns the transcriber side of the provider.
func (o *OpenAI) STT() Transcriber { return openAISTT{o} }

// TTS returns the synthesizer side of the provider.
func (o *OpenAI) TTS() Synthesizer { return openAITTS{o} }

type openAISTT struct{ o *OpenAI }

func (s openAISTT) ModelName() string { return s.o.cfg.STTModel }

func (s openAISTT) Transcribe(ctx context.Context, audio io.Reader, filename, lang string) (Transcript, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("model", s.o.cfg.STTModel)
	_ = mw.WriteField("response_format", "verbose_json")
	if lang != "" {
		_ = mw.WriteField("language", lang)
	}
	if filename == "" {
		filename = "audio.webm"
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return Transcript{}, err
	}
	if _, err := io.Copy(fw, audio); err != nil {
		return Transcript{}, err
	}
	if err := mw.Close(); err != nil {
		return Transcript{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.o.cfg.BaseURL+"/audio/transcriptions", &body)
	if err != nil {
		return Transcript{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.o.cfg.APIKey)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := s.o.client.Do(req)
	if err != nil {
		return Transcript{}, fmt.Errorf("%w: %v", ErrProvider, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
			return Transcript{}, fmt.Errorf("%w: %w: transcription status %d", ErrProvider, ErrRejected, resp.StatusCode)
		}
		return Transcript{}, fmt.Errorf("%w: transcription status %d", ErrProvider, resp.StatusCode)
	}
	var out struct {
		Text     string  `json:"text"`
		Duration float64 `json:"duration"`
		Segments []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Text  string  `json:"text"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Transcript{}, fmt.Errorf("%w: decode transcription: %v", ErrProvider, err)
	}
	tr := Transcript{Text: strings.TrimSpace(out.Text), Seconds: out.Duration}
	for _, sg := range out.Segments {
		if t := strings.TrimSpace(sg.Text); t != "" {
			tr.Segments = append(tr.Segments, Segment{Start: sg.Start, End: sg.End, Text: t})
		}
	}
	return tr, nil
}

type openAITTS struct{ o *OpenAI }

func (s openAITTS) ModelName() string { return s.o.cfg.TTSModel }

func (s openAITTS) Synthesize(ctx context.Context, text, voice string) (Speech, error) {
	if voice == "" {
		voice = s.o.cfg.TTSVoice
	}
	payload, _ := json.Marshal(map[string]any{
		"model": s.o.cfg.TTSModel, "input": text, "voice": voice, "response_format": "mp3",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.o.cfg.BaseURL+"/audio/speech", bytes.NewReader(payload))
	if err != nil {
		return Speech{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.o.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.o.client.Do(req)
	if err != nil {
		return Speech{}, fmt.Errorf("%w: %v", ErrProvider, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return Speech{}, fmt.Errorf("%w: speech status %d", ErrProvider, resp.StatusCode)
	}
	audio, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return Speech{}, fmt.Errorf("%w: %v", ErrProvider, err)
	}
	return Speech{Audio: audio, ContentType: "audio/mpeg"}, nil
}

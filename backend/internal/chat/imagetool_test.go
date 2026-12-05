package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/imagegen"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

const testImageID = "11111111-2222-3333-4444-555555555555"

type imageFake struct {
	reqs   []ImageRequest
	genErr error
	loaded map[string]ImageFile
	attach *ImageFile
	audits []string
}

func (f *imageFake) ops() *ImageOps {
	return &ImageOps{
		Generate: func(_ context.Context, req ImageRequest) ([]StoredImage, error) {
			f.reqs = append(f.reqs, req)
			if f.genErr != nil {
				return nil, f.genErr
			}
			out := make([]StoredImage, 0, req.Count)
			for i := 0; i < req.Count; i++ {
				out = append(out, StoredImage{
					ID: fmt.Sprintf("%08d-2222-3333-4444-555555555555", i), MediaType: "image/png", Data: []byte("png"),
					Prompt: req.Prompt, RevisedPrompt: "rewritten", Provider: "openai", Model: "gpt-image-1",
				})
			}
			return out, nil
		},
		Load: func(_ context.Context, id string) (ImageFile, error) {
			if img, ok := f.loaded[id]; ok {
				return img, nil
			}
			return ImageFile{}, ErrImageNotFound
		},
		LatestAttachment: func(context.Context) (ImageFile, error) {
			if f.attach == nil {
				return ImageFile{}, ErrNoAttachment
			}
			return *f.attach, nil
		},
		Audit: func(_ context.Context, name, input, status, errText string, _ time.Duration) {
			f.audits = append(f.audits, name+"|"+input+"|"+status+"|"+errText)
		},
	}
}

func imageTool(t *testing.T, name string, opts ImageToolOptions) tool.Tool[Deps] {
	t.Helper()
	for _, tl := range ImageTools(opts) {
		if tl.Name == name {
			return tl
		}
	}
	t.Fatalf("tool %s missing", name)
	return tool.Tool[Deps]{}
}

var testImageOpts = ImageToolOptions{Providers: []string{"openai", "gemini"}, MaxPerCall: 3}

func TestImageToolsSchemasAdvertiseProvidersAndLimits(t *testing.T) {
	tools := ImageTools(testImageOpts)
	if len(tools) != 3 {
		t.Fatalf("want 3 tools, got %d", len(tools))
	}
	for _, tl := range tools {
		var schema map[string]any
		if err := json.Unmarshal(tl.Schema, &schema); err != nil {
			t.Fatalf("%s schema: %v", tl.Name, err)
		}
	}
	gen := string(imageTool(t, GenerateImageToolName, testImageOpts).Schema)
	if !strings.Contains(gen, `["openai","gemini"]`) || !strings.Contains(gen, "1-3") {
		t.Fatalf("generate schema: %s", gen)
	}
}

func TestGenerateImageReturnsMarkersAndVisionParts(t *testing.T) {
	f := &imageFake{}
	tl := imageTool(t, GenerateImageToolName, testImageOpts)
	res, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"a red fox","count":2,"size":"wide","provider":"gemini"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Parts) != 2 || res.Parts[0].Kind != model.PartImage {
		t.Fatalf("parts: %+v", res.Parts)
	}
	ids := ImageIDsIn(res.Text)
	if len(ids) != 2 || ids[0] != "00000000-2222-3333-4444-555555555555" {
		t.Fatalf("markers: %v in %q", ids, res.Text)
	}
	r := f.reqs[0]
	if r.Prompt != "a red fox" || r.Count != 2 || r.Provider != "gemini" || r.Size != "wide" || r.Source != nil {
		t.Fatalf("request: %+v", r)
	}
	if len(f.audits) != 1 || !strings.HasPrefix(f.audits[0], "generate_image|a red fox|success|") {
		t.Fatalf("audit: %v", f.audits)
	}
}

func TestGenerateImageClampsCountAndValidates(t *testing.T) {
	f := &imageFake{}
	tl := imageTool(t, GenerateImageToolName, testImageOpts)
	if _, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"x","count":99}`)); err != nil {
		t.Fatal(err)
	}
	if f.reqs[0].Count != 3 {
		t.Fatalf("count clamp: %d", f.reqs[0].Count)
	}
	for name, args := range map[string]string{
		"empty prompt":     `{"prompt":"   "}`,
		"unknown provider": `{"prompt":"x","provider":"stability"}`,
		"bad json":         `{`,
		"huge prompt":      `{"prompt":"` + strings.Repeat("a", maxImagePromptRunes+1) + `"}`,
	} {
		_, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(args))
		var retry *model.ModelRetry
		if !errors.As(err, &retry) {
			t.Errorf("%s: want ModelRetry, got %v", name, err)
		}
	}
}

func TestImageToolsDeferForApprovalBeforeAnyWork(t *testing.T) {
	f := &imageFake{}
	opts := testImageOpts
	opts.RequireApproval = true
	for name, args := range map[string]string{
		GenerateImageToolName: `{"prompt":"a lighthouse"}`,
		EditImageToolName:     `{"prompt":"add fog","image_id":"` + testImageID + `"}`,
	} {
		tl := imageTool(t, name, opts)
		_, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(args))
		var deferred *tool.Deferred
		if !errors.As(err, &deferred) || deferred.Kind != tool.DeferApproval {
			t.Fatalf("%s: want approval deferral, got %v", name, err)
		}
		if !strings.Contains(deferred.Reason, "1 image(s)") {
			t.Fatalf("%s reason: %q", name, deferred.Reason)
		}
	}
	if len(f.reqs) != 0 {
		t.Fatal("provider must not be called before approval")
	}
	f.loaded = map[string]ImageFile{testImageID: {ID: testImageID, Data: []byte("p"), MediaType: "image/png"}}
	approved := tool.WithApprovedCall(context.Background())
	if _, err := imageTool(t, GenerateImageToolName, opts).Exec(approved, Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"a lighthouse"}`)); err != nil {
		t.Fatalf("approved: %v", err)
	}
	if len(f.reqs) != 1 {
		t.Fatal("approved call must generate")
	}
}

func TestImagePromptsAreRedactedEverywhere(t *testing.T) {
	f := &imageFake{}
	opts := testImageOpts
	opts.RequireApproval = true
	secret := "sk-abcdefghijklmnopqrstuvwxyz0123456789"
	args := json.RawMessage(`{"prompt":"a logo, key ` + secret + `"}`)
	_, err := imageTool(t, GenerateImageToolName, opts).Exec(context.Background(), Deps{Images: f.ops()}, args)
	var deferred *tool.Deferred
	if !errors.As(err, &deferred) || strings.Contains(deferred.Reason, secret) || !strings.Contains(deferred.Reason, "REDACTED") {
		t.Fatalf("approval reason leaks the secret: %v", err)
	}
	opts.RequireApproval = false
	if _, err := imageTool(t, GenerateImageToolName, opts).Exec(context.Background(), Deps{Images: f.ops()}, args); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.reqs[0].Prompt, secret) || strings.Contains(strings.Join(f.audits, " "), secret) {
		t.Fatalf("secret reached the provider or audit: %+v %v", f.reqs[0], f.audits)
	}
	f.genErr = errors.New("boom " + secret)
	f.audits = nil
	if _, err := imageTool(t, GenerateImageToolName, opts).Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(f.audits, " "), secret) || !strings.Contains(f.audits[0], "failed") {
		t.Fatalf("audit error must be redacted: %v", f.audits)
	}
}

func TestEditImageResolvesSource(t *testing.T) {
	f := &imageFake{loaded: map[string]ImageFile{testImageID: {ID: testImageID, Data: []byte("orig"), MediaType: "image/jpeg"}}}
	tl := imageTool(t, EditImageToolName, testImageOpts)

	if _, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"add fog","image_id":"`+testImageID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if src := f.reqs[0].Source; src == nil || src.ID != testImageID || string(src.Data) != "orig" {
		t.Fatalf("source by id: %+v", f.reqs[0].Source)
	}

	res, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"x","use_attachment":true}`))
	if err != nil || !strings.Contains(res.Text, "has not attached") || len(f.reqs) != 1 {
		t.Fatalf("missing attachment: %v %q", err, res.Text)
	}
	f.attach = &ImageFile{Data: []byte("upload"), MediaType: "image/png"}
	if _, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"x","use_attachment":true}`)); err != nil {
		t.Fatal(err)
	}
	if src := f.reqs[1].Source; src == nil || src.ID != "" || string(src.Data) != "upload" {
		t.Fatalf("source by attachment: %+v", f.reqs[1].Source)
	}

	res, err = tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"x","image_id":"99999999-2222-3333-4444-555555555555"}`))
	if err != nil || !strings.Contains(res.Text, "not found") {
		t.Fatalf("unknown id: %v %q", err, res.Text)
	}

	var retry *model.ModelRetry
	if _, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"x"}`)); !errors.As(err, &retry) {
		t.Fatalf("no source must ask the model to choose: %v", err)
	}
}

func TestImageFailuresAreModelVisibleWithoutDetail(t *testing.T) {
	tl := imageTool(t, GenerateImageToolName, testImageOpts)
	cases := map[error]string{
		imagegen.ErrRejected: "refused",
		ErrImageBudget:       "budget",
		fmt.Errorf("%w: openai status 500 sk-leaky-secret-value-123456", imagegen.ErrProvider): "failed on the provider side",
	}
	for cause, want := range cases {
		f := &imageFake{genErr: cause}
		res, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"prompt":"x"}`))
		if err != nil || !strings.Contains(res.Text, want) || strings.Contains(res.Text, "sk-leaky") {
			t.Errorf("%v: %v %q", cause, err, res.Text)
		}
	}
}

func TestImageToolsWithoutBackend(t *testing.T) {
	for _, name := range []string{GenerateImageToolName, EditImageToolName, ViewImageToolName} {
		args := `{"prompt":"x","use_attachment":true,"image_id":"` + testImageID + `"}`
		res, err := imageTool(t, name, testImageOpts).Exec(context.Background(), Deps{}, json.RawMessage(args))
		if err != nil || !strings.Contains(res.Text, "not available") {
			t.Errorf("%s: %v %q", name, err, res.Text)
		}
	}
}

func TestViewImageAttachesBytes(t *testing.T) {
	f := &imageFake{loaded: map[string]ImageFile{testImageID: {ID: testImageID, Data: []byte("p"), MediaType: "image/png", Prompt: "a fox"}}}
	tl := imageTool(t, ViewImageToolName, testImageOpts)
	res, err := tl.Exec(context.Background(), Deps{Images: f.ops()}, json.RawMessage(`{"image_id":"`+testImageID+`"}`))
	if err != nil || len(res.Parts) != 1 || !strings.Contains(res.Text, "a fox") {
		t.Fatalf("view: %v %+v", err, res)
	}
	if strings.Contains(res.Text, imageMarkerPrefix) {
		t.Fatal("viewing must not re-tag the image for inline rendering")
	}
}

func TestImageIDsIn(t *testing.T) {
	text := "x " + ImageMarker(testImageID) + " y " + ImageMarker(testImageID) + " [herbie-image:not-an-id]"
	if got := ImageIDsIn(text); len(got) != 1 || got[0] != testImageID {
		t.Fatalf("ids: %v", got)
	}
}

func TestPromptForAddsImageGuidanceOnlyWithTheTool(t *testing.T) {
	without := promptFor(RunSpec{}, nil)
	with := promptFor(RunSpec{}, ImageTools(testImageOpts))
	if strings.Contains(without, "generate_image") || !strings.Contains(with, "generate_image") {
		t.Fatal("guidance must follow tool registration")
	}
}

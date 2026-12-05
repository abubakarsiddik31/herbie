package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abubakarsiddik31/golem-chatbot/internal/imagegen"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

// Tool names for image work.
const (
	GenerateImageToolName = "generate_image"
	EditImageToolName     = "edit_image"
	ViewImageToolName     = "view_image"
)

// imageMarkerPrefix opens the tag that marks a stored image inside a tool
// result so the transcript can render it inline under the answer that follows.
const imageMarkerPrefix = "[herbie-image:"

var imageMarkerRE = regexp.MustCompile(`\[herbie-image:([0-9a-fA-F-]{36})\]`)

// ImageMarker renders the transcript marker for a stored image.
func ImageMarker(id string) string { return imageMarkerPrefix + id + "]" }

// ImageIDsIn returns the stored-image IDs tagged in tool result text, in
// order, without duplicates.
func ImageIDsIn(text string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, m := range imageMarkerRE.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			ids = append(ids, m[1])
		}
	}
	return ids
}

var (
	// ErrImageNotFound means the requested stored image does not exist (or is
	// not the caller's).
	ErrImageNotFound = errors.New("image not found")
	// ErrNoAttachment means the conversation has no user-attached image.
	ErrNoAttachment = errors.New("no attached image in this conversation")
	// ErrImageBudget means the user's usage budget refuses more spend.
	ErrImageBudget = errors.New("usage budget reached")
)

// ImageFile is an image's bytes with its identity (ID is empty for a
// user-attached image that is not in the gallery).
type ImageFile struct {
	ID        string
	Data      []byte
	MediaType string
	Prompt    string
}

// ImageRequest is one generation or edit the tools hand to the backend.
type ImageRequest struct {
	Prompt   string
	Size     string
	Provider string
	Count    int
	Source   *ImageFile
}

// StoredImage is a generated image after it was stored and metered.
type StoredImage struct {
	ID            string
	MediaType     string
	Data          []byte
	Prompt        string
	RevisedPrompt string
	Provider      string
	Model         string
}

// ImageOps is the run-scoped image backend: it stores, meters, and loads
// images for the run's conversation. Nil on Deps means image tools answer
// that the feature is unavailable.
type ImageOps struct {
	Generate         func(ctx context.Context, req ImageRequest) ([]StoredImage, error)
	Load             func(ctx context.Context, id string) (ImageFile, error)
	LatestAttachment func(ctx context.Context) (ImageFile, error)
	// Audit records an execution; prompt and error text arrive redacted.
	Audit func(ctx context.Context, tool, input, status, errText string, dur time.Duration)
}

// ImageToolOptions are the registration-time facts of the image tools.
type ImageToolOptions struct {
	// Providers are the available provider names in preference order.
	Providers  []string
	MaxPerCall int
	// RequireApproval defers generation and edits for user confirmation.
	RequireApproval bool
}

const (
	maxImagePromptRunes = 4000
	imageToolTimeout    = 4 * time.Minute
)

func imageSchemas(opts ImageToolOptions) (generate, edit, view json.RawMessage) {
	providers, _ := json.Marshal(opts.Providers)
	maxN := opts.MaxPerCall
	if maxN < 1 {
		maxN = 1
	}
	common := fmt.Sprintf(`
    "size": {"type": "string", "enum": ["auto", "square", "landscape", "portrait"], "description": "Image shape. Defaults to auto."},
    "provider": {"type": "string", "enum": %s, "description": "Image provider; omit to use the default."}`, providers)
	generate = json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "prompt": {"type": "string", "description": "A detailed description of the image to create: subject, style, composition, lighting, colours."},
    "count": {"type": "integer", "description": "How many variations to create (1-%d, default 1)."},%s
  },
  "required": ["prompt"]
}`, maxN, common))
	edit = json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "prompt": {"type": "string", "description": "What to change, e.g. 'make the sky a sunset' or 'remove the person on the left'. Describe the change, not the whole image."},
    "image_id": {"type": "string", "description": "The image_id of a previously generated image to edit. Prefer this when editing an image created earlier in the chat."},
    "use_attachment": {"type": "boolean", "description": "Set true to edit the image the user most recently attached to the conversation instead of a generated one."},
    "count": {"type": "integer", "description": "How many variations to create (1-%d, default 1)."},%s
  },
  "required": ["prompt"]
}`, maxN, common))
	view = json.RawMessage(`{
  "type": "object",
  "properties": {
    "image_id": {"type": "string", "description": "The image_id of a previously generated image to look at again."}
  },
  "required": ["image_id"]
}`)
	return generate, edit, view
}

// ImageTools builds generate_image, edit_image, and view_image. The caller
// registers them only when at least one provider is available.
func ImageTools(opts ImageToolOptions) []tool.Tool[Deps] {
	if opts.MaxPerCall < 1 {
		opts.MaxPerCall = 1
	}
	genSchema, editSchema, viewSchema := imageSchemas(opts)
	run := func(name string, edit bool) func(ctx context.Context, deps Deps, args json.RawMessage) (tool.Result, error) {
		return func(ctx context.Context, deps Deps, raw json.RawMessage) (tool.Result, error) {
			return execImageTool(ctx, deps, opts, name, edit, raw)
		}
	}
	return []tool.Tool[Deps]{
		{
			Name:        GenerateImageToolName,
			Description: "Create a new image from a text description with an AI image model. The result is shown to the user inline and attached for you to inspect. Costs money, so call it only when the user wants an image.",
			Schema:      genSchema,
			Timeout:     imageToolTimeout,
			MaxRetries:  tool.RetryLimit(1),
			Exec:        run(GenerateImageToolName, false),
		},
		{
			Name:        EditImageToolName,
			Description: "Edit an existing image: one generated earlier in this chat (by image_id) or the image the user attached (use_attachment). Produces a new image and keeps the original.",
			Schema:      editSchema,
			Timeout:     imageToolTimeout,
			MaxRetries:  tool.RetryLimit(1),
			Exec:        run(EditImageToolName, true),
		},
		{
			Name:        ViewImageToolName,
			Description: "Look at an image generated earlier in this chat again, by image_id. Use it to answer questions about, or critique, an image from a previous turn before editing it.",
			Schema:      viewSchema,
			Timeout:     30 * time.Second,
			MaxRetries:  tool.RetryLimit(1),
			Exec: func(ctx context.Context, deps Deps, raw json.RawMessage) (tool.Result, error) {
				return execViewImage(ctx, deps, raw)
			},
		},
	}
}

type imageArgs struct {
	Prompt        string `json:"prompt"`
	Size          string `json:"size"`
	Provider      string `json:"provider"`
	Count         int    `json:"count"`
	ImageID       string `json:"image_id"`
	UseAttachment bool   `json:"use_attachment"`
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func execImageTool(ctx context.Context, deps Deps, opts ImageToolOptions, name string, edit bool, raw json.RawMessage) (tool.Result, error) {
	var a imageArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return tool.Result{}, &model.ModelRetry{Err: errors.New("provide valid arguments")}
	}
	a.Prompt = strings.TrimSpace(vault.RedactSecrets(a.Prompt, nil))
	if a.Prompt == "" {
		return tool.Result{}, &model.ModelRetry{Err: errors.New(`provide a non-empty "prompt"`)}
	}
	if utf8.RuneCountInString(a.Prompt) > maxImagePromptRunes {
		return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf("prompt is too long; keep it under %d characters", maxImagePromptRunes)}
	}
	provider := strings.ToLower(strings.TrimSpace(a.Provider))
	if provider != "" && !contains(opts.Providers, provider) {
		return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf("provider %q is not available; use one of %s", provider, strings.Join(opts.Providers, ", "))}
	}
	if edit && a.ImageID == "" && !a.UseAttachment {
		return tool.Result{}, &model.ModelRetry{Err: errors.New(`provide "image_id" of a generated image, or set "use_attachment" to edit the user's attached image`)}
	}
	count := a.Count
	if count < 1 {
		count = 1
	}
	if count > opts.MaxPerCall {
		count = opts.MaxPerCall
	}

	if opts.RequireApproval && !tool.CallApproved(ctx) {
		verb := "Generate"
		if edit {
			verb = "Edit"
		}
		reason := fmt.Sprintf("%s %d image(s): %q", verb, count, clipRunes(a.Prompt, 200))
		if provider != "" {
			reason += " via " + provider
		}
		return tool.Result{}, &tool.Deferred{Kind: tool.DeferApproval, Reason: reason}
	}
	if deps.Images == nil {
		return tool.Text("Image generation is not available in this context."), nil
	}

	req := ImageRequest{Prompt: a.Prompt, Size: a.Size, Provider: provider, Count: count}
	if edit {
		src, err := resolveImageSource(ctx, deps.Images, a)
		if err != nil {
			return imageFailure(err), nil
		}
		req.Source = &src
	}

	start := time.Now()
	images, err := deps.Images.Generate(ctx, req)
	dur := time.Since(start)
	if err != nil {
		auditImage(ctx, deps, name, a.Prompt, "failed", err, dur)
		return imageFailure(err), nil
	}
	auditImage(ctx, deps, name, a.Prompt, "success", nil, dur)
	return imageResult(images), nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func resolveImageSource(ctx context.Context, ops *ImageOps, a imageArgs) (ImageFile, error) {
	if a.ImageID != "" {
		return ops.Load(ctx, strings.TrimSpace(a.ImageID))
	}
	return ops.LatestAttachment(ctx)
}

func auditImage(ctx context.Context, deps Deps, name, prompt, status string, err error, dur time.Duration) {
	if deps.Images == nil || deps.Images.Audit == nil {
		return
	}
	errText := ""
	if err != nil {
		errText = vault.RedactSecrets(err.Error(), nil)
	}
	deps.Images.Audit(ctx, name, clipRunes(prompt, 500), status, errText, dur)
}

// imageFailure turns a backend error into a model-visible failure without
// provider detail.
func imageFailure(err error) tool.Result {
	switch {
	case errors.Is(err, ErrImageNotFound):
		return tool.Text("That image was not found. It may have been deleted; generate a new one.")
	case errors.Is(err, ErrNoAttachment):
		return tool.Text("The user has not attached an image in this conversation. Ask them to attach one, or edit a generated image by image_id.")
	case errors.Is(err, ErrImageBudget):
		return tool.Text("Image generation is blocked because the user's usage budget is reached. Tell the user.")
	case errors.Is(err, imagegen.ErrUnavailable):
		return tool.Text("That image provider is not available. Omit the provider to use the default.")
	case errors.Is(err, imagegen.ErrRejected):
		return tool.Text("The image provider refused this request. Adjust the prompt (avoid disallowed content) and try again, or tell the user.")
	}
	return tool.Text("Image generation failed on the provider side. Tell the user it is temporarily unavailable.")
}

func imageResult(images []StoredImage) tool.Result {
	var sb strings.Builder
	parts := make([]model.Part, 0, len(images))
	fmt.Fprintf(&sb, "Created %d image(s) with %s (%s). They are shown to the user inline and attached here for you to inspect.\n", len(images), images[0].Provider, images[0].Model)
	for _, img := range images {
		fmt.Fprintf(&sb, "- image_id: %s %s", img.ID, ImageMarker(img.ID))
		if img.RevisedPrompt != "" {
			fmt.Fprintf(&sb, " (the provider rewrote the prompt as: %q)", clipRunes(img.RevisedPrompt, 300))
		}
		sb.WriteByte('\n')
		parts = append(parts, model.ImageData(img.MediaType, img.Data))
	}
	sb.WriteString("To change one, call edit_image with its image_id. Do not paste the marker text in your answer; describe the result briefly.")
	return tool.Result{Text: sb.String(), Parts: parts}
}

func execViewImage(ctx context.Context, deps Deps, raw json.RawMessage) (tool.Result, error) {
	var a imageArgs
	if err := json.Unmarshal(raw, &a); err != nil || strings.TrimSpace(a.ImageID) == "" {
		return tool.Result{}, &model.ModelRetry{Err: errors.New(`provide an "image_id"`)}
	}
	if deps.Images == nil {
		return tool.Text("Image viewing is not available in this context."), nil
	}
	img, err := deps.Images.Load(ctx, strings.TrimSpace(a.ImageID))
	if err != nil {
		return imageFailure(err), nil
	}
	text := fmt.Sprintf("image_id: %s", img.ID)
	if img.Prompt != "" {
		text += fmt.Sprintf("\nIt was created from the prompt: %q", clipRunes(img.Prompt, 300))
	}
	return tool.Result{Text: text, Parts: []model.Part{model.ImageData(img.MediaType, img.Data)}}, nil
}

const imageGuidance = `

You can create and edit images with generate_image and edit_image. Use generate_image when the user asks you to draw, design, illustrate, or visualise something; write a rich prompt (subject, style, composition, lighting) rather than echoing a short request. When the user wants to change an image, call edit_image with the image_id from the earlier result (or use_attachment for an image they attached) and describe only the change. Use view_image to look at an earlier image again before critiquing or describing it. The created image is displayed to the user automatically: reply with a short description or follow-up question, never raw markers, IDs, or markdown image links.`

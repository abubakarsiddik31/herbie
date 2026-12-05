package config

import "testing"

func imageEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
}

func TestImageDefaults(t *testing.T) {
	imageEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	img := cfg.Image
	if img.Disabled || !img.RequireApproval || img.MaxPerCall != 4 || img.Default != "" {
		t.Fatalf("defaults: %+v", img)
	}
	if img.OpenAIModel != "gpt-image-1" || img.GeminiModel != "gemini-2.5-flash-image" {
		t.Fatalf("models: %+v", img)
	}
}

func TestImageOverrides(t *testing.T) {
	imageEnv(t)
	t.Setenv("IMAGE_ENABLED", "false")
	t.Setenv("IMAGE_PROVIDER", " Gemini ")
	t.Setenv("IMAGE_REQUIRE_APPROVAL", "false")
	t.Setenv("IMAGE_MAX_PER_CALL", "2")
	t.Setenv("IMAGE_OPENAI_MODEL", "dall-e-3")
	t.Setenv("IMAGE_OPENAI_USD_PER_IMAGE", "0.08")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	img := cfg.Image
	if !img.Disabled || img.Default != "gemini" || img.RequireApproval || img.MaxPerCall != 2 ||
		img.OpenAIModel != "dall-e-3" || img.OpenAIUSDPerImage != 0.08 {
		t.Fatalf("overrides: %+v", img)
	}
}

func TestImageRejectsBadSettings(t *testing.T) {
	for name, env := range map[string][2]string{
		"provider":  {"IMAGE_PROVIDER", "stability"},
		"per call":  {"IMAGE_MAX_PER_CALL", "0"},
		"too many":  {"IMAGE_MAX_PER_CALL", "11"},
		"rate":      {"IMAGE_OPENAI_USD_PER_IMAGE", "-1"},
		"bad float": {"IMAGE_GEMINI_USD_PER_IMAGE", "abc"},
	} {
		imageEnv(t)
		t.Setenv(env[0], env[1])
		if _, err := Load(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

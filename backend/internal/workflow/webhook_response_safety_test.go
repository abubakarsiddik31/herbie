package workflow

import "testing"

func TestSafeResponseHeaders(t *testing.T) {
	got := SafeResponseHeaders(map[string]string{
		"Set-Cookie":                  "refresh_token=evil; Path=/api/auth",
		"set-cookie":                  "x=y",
		"Location":                    "https://evil.example",
		"Content-Security-Policy":     "default-src *",
		"Access-Control-Allow-Origin": "*",
		"Connection":                  "close",
		"X-Frame-Options":             "ALLOWALL",
		"X-Forwarded-For":             "1.2.3.4",
		"X-Injected":                  "a\r\nSet-Cookie: z=1",
		"Cache-Control":               "no-store",
		"X-Custom-Thing":              "ok",
		"Content-Type":                "application/json",
	})
	want := map[string]string{"Cache-Control": "no-store", "X-Custom-Thing": "ok", "Content-Type": "application/json"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("missing %s in %v", k, got)
		}
	}
}

func TestSafeResponseStatus(t *testing.T) {
	cases := map[int]int{0: 200, 200: 200, 201: 201, 204: 204, 301: 200, 302: 200, 100: 200, 404: 404, 503: 503, 600: 200}
	for in, want := range cases {
		if got := SafeResponseStatus(in); got != want {
			t.Errorf("status %d => %d, want %d", in, got, want)
		}
	}
}

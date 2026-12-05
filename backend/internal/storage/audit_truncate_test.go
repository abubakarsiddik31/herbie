package storage

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// S-07: a multibyte character split at the 2000-byte boundary makes the
// summary invalid UTF-8 and Postgres rejects the insert, losing the audit
// row. Truncation must respect rune boundaries.
func TestTruncateUTF8KeepsRuneBoundaries(t *testing.T) {
	// A two-byte rune ending exactly at the cap is kept whole.
	twoByte := strings.Repeat("a", 1998) + "é" + "tail"
	if got := truncateUTF8(twoByte, 2000); len(got) != 2000 || !strings.HasSuffix(got, "é") {
		t.Fatalf("cut = %d bytes, want 2000 ending on the accent", len(got))
	}
	// A four-byte rune straddling the boundary is dropped whole, not cut.
	fourByte := strings.Repeat("a", 1998) + "🙂" + strings.Repeat("b", 10)
	if got := truncateUTF8(fourByte, 2000); len(got) != 1998 {
		t.Fatalf("cut length = %d, want 1998 (emoji dropped whole)", len(got))
	}
	for _, cut := range []string{
		truncateUTF8(twoByte, 2000),
		truncateUTF8(fourByte, 2000),
		truncateUTF8(strings.Repeat("héllo→", 400), 2000), // 3600 bytes of multibyte
	} {
		if !utf8.ValidString(cut) {
			t.Fatalf("cut %q is not valid UTF-8", cut)
		}
	}
	// Short strings pass through untouched.
	if got := truncateUTF8("héllo", 2000); got != "héllo" {
		t.Fatalf("short string changed: %q", got)
	}
}

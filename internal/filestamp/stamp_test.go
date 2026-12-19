package filestamp

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestStampString(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a")
	if err := os.WriteFile(p, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	s := New(fi).String()
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		t.Fatalf("got %q, want 3 colon-separated fields", s)
	}
	if parts[0] != "5" {
		t.Fatalf("size = %q, want 5", parts[0])
	}
	if parts[1] != strconv.FormatInt(fi.ModTime().UnixNano(), 10) {
		t.Fatalf("mod = %q, want %d", parts[1], fi.ModTime().UnixNano())
	}
	if _, err := strconv.ParseUint(parts[2], 10, 64); err != nil {
		t.Fatalf("ino = %q: %v", parts[2], err)
	}
}

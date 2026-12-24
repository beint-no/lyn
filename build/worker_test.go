package build

import (
	"path/filepath"
	"strings"
	"testing"
)

const workerConfig = `name = "example"
main = "worker.js"
compatibility_date = "2026-12-16"
workers_dev = false
preview_urls = false
domains = ["example.no"]

[assets]
directory = "./public"
not_found_handling = "404-page"
run_worker_first = ["/submit", "/api/*"]
`

func TestWorkerConfigEdits(t *testing.T) {
	d := t.TempDir()
	copyTree(t, "../example", d)
	write(t, d, "worker.js", `export default { fetch() { return new Response("ok"); } };`)
	write(t, d, workerFile, workerConfig)
	b := NewBuilder(d)
	if _, err := b.Build(); err != nil {
		t.Fatal(err)
	}
	invalid := strings.Replace(workerConfig, "workers_dev = false", "workers_dev = true", 1)
	write(t, d, workerFile, invalid)
	if _, err := NewBuilder(d).Build(); err == nil || !strings.Contains(err.Error(), "workers_dev = false") {
		t.Fatalf("expected a workers_dev error in a new build, got %v", err)
	}
	b.Changed(filepath.Join(d, workerFile), false)
	if _, err := b.Build(); err == nil || !strings.Contains(err.Error(), "workers_dev = false") {
		t.Fatalf("expected a workers_dev error in serve mode, got %v", err)
	}
	write(t, d, workerFile, workerConfig)
	b.Changed(filepath.Join(d, workerFile), false)
	if _, err := b.Build(); err != nil {
		t.Fatal(err)
	}
}

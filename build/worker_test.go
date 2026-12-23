package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerFirst(t *testing.T) {
	for _, c := range []struct {
		name     string
		patterns []string
		path     string
		want     bool
	}{
		{"exact", []string{"/submit"}, "/submit", true},
		{"different path", []string{"/submit"}, "/submit/extra", false},
		{"deep wildcard", []string{"/api/*"}, "/api/private/ping", true},
		{"middle wildcard", []string{"/api/*/ping"}, "/api/private/deep/ping", true},
		{"literal punctuation", []string{"/api/ping.json"}, "/api/pingxjson", false},
		{"excluded path", []string{"/api/*", "!/api/private/*"}, "/api/private/ping", false},
		{"exclusion first", []string{"!/api/private/*", "/api/*"}, "/api/private/ping", false},
		{"outside exclusion", []string{"/api/*", "!/api/private/*"}, "/api/public/ping", true},
		{"only exclusion", []string{"!/api/private/*"}, "/api/public/ping", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := workerFirst(c.patterns, c.path); got != c.want {
				t.Fatalf("workerFirst(%v, %q) = %v; want %v", c.patterns, c.path, got, c.want)
			}
		})
	}
}

func TestWorkerCacheable(t *testing.T) {
	for _, c := range []struct {
		name string
		src  string
		want bool
	}{
		{"static cf config", `import { bindings, defineConfig } from "cf/config"; export default defineConfig({ worker: { entrypoint: "worker.js" } });`, true},
		{"static wrangler config", `import { defineWranglerConfig } from "wrangler/experimental-config"; export default defineWranglerConfig({ assetsDirectory: "./public" });`, true},
		{"relative import", `import { domains } from "./domains.ts"; export default {};`, false},
		{"parent relative import", `import x from "../shared.ts"; export default x;`, false},
		{"side effect relative import", `import "./setup.ts"; export default {};`, false},
		{"multiline relative import", "import {\n  domains,\n} from \"./domains.ts\";\nexport default {};", false},
		{"dynamic import", `export default async () => (await import("./cfg.ts")).default;`, false},
		{"require", `const cfg = require("./cfg.json"); export default cfg;`, false},
		{"process env", `export default { worker: { name: process.env.NAME } };`, false},
		{"node builtin", `import fs from "node:fs"; export default {};`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := workerCacheable([]byte(c.src)); got != c.want {
				t.Fatalf("workerCacheable(%s) = %v; want %v", c.name, got, c.want)
			}
		})
	}
}

func TestWorkerConfigCache(t *testing.T) {
	validCF := `export default { worker: { name: "example", entrypoint: "worker.js", workersDev: false, previewUrls: false, domains: ["example.no"], assets: { notFoundHandling: "404-page", runWorkerFirst: ["/submit", "/api/*"] } } };`
	validWR := `export default { assetsDirectory: "./public" };`
	setup := func(t *testing.T) string {
		t.Helper()
		d := t.TempDir()
		copyTree(t, "../example", d)
		write(t, d, "worker.js", `export default { fetch(req) { const u = new URL(req.url); if (u.pathname === "/api/ping") return new Response("ok"); return new Response("no"); } };`)
		write(t, d, "cloudflare.config.ts", validCF)
		write(t, d, "wrangler.config.ts", validWR)
		return d
	}

	t.Run("cold build works without node for cloudflare.config.ts and sky.toml", func(t *testing.T) {
		d := setup(t)
		t.Setenv("PATH", "")
		if _, err := NewBuilder(d).Build(); err != nil {
			t.Fatalf("expected cold build without node for cloudflare.config.ts: %v", err)
		}

		d2 := t.TempDir()
		copyTree(t, "../example", d2)
		write(t, d2, "worker.js", `export default { fetch(req) { const u = new URL(req.url); if (u.pathname === "/api/ping") return new Response("ok"); return new Response("no"); } };`)
		write(t, d2, "sky.toml", `
name = "example"
main = "worker.js"
workers_dev = false
preview_urls = false
domains = ["example.no"]
[assets]
directory = "./public"
not_found_handling = "404-page"
run_worker_first = ["/submit", "/api/*"]
`)
		if _, err := NewBuilder(d2).Build(); err != nil {
			t.Fatalf("expected cold build without node for sky.toml: %v", err)
		}
	})

	t.Run("persists across builders without node", func(t *testing.T) {
		d := setup(t)
		if _, err := NewBuilder(d).Build(); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", "")
		if _, err := NewBuilder(d).Build(); err != nil {
			t.Fatalf("expected cached worker config without node: %v", err)
		}
	})

	t.Run("invalidates on cloudflare and wrangler edits", func(t *testing.T) {
		d := setup(t)
		if _, err := NewBuilder(d).Build(); err != nil {
			t.Fatal(err)
		}
		write(t, d, "cloudflare.config.ts", strings.Replace(validCF, "workersDev: false", "workersDev: true", 1))
		if _, err := NewBuilder(d).Build(); err == nil || !strings.Contains(err.Error(), "workersDev: false") {
			t.Fatalf("expected workersDev error after edit, got %v", err)
		}
		write(t, d, "cloudflare.config.ts", validCF)
		write(t, d, "wrangler.config.ts", strings.Replace(validWR, "./public", "./dist", 1))
		if _, err := NewBuilder(d).Build(); err == nil || !strings.Contains(err.Error(), "assetsDirectory") {
			t.Fatalf("expected assetsDirectory error after wrangler edit, got %v", err)
		}
	})

	t.Run("serve mode updates and caches", func(t *testing.T) {
		d := setup(t)
		b := NewBuilder(d)
		if _, err := b.Build(); err != nil {
			t.Fatal(err)
		}
		write(t, d, "cloudflare.config.ts", strings.Replace(validCF, "workersDev: false", "workersDev: true", 1))
		b.Changed(filepath.Join(d, "cloudflare.config.ts"), false)
		if _, err := b.Build(); err == nil || !strings.Contains(err.Error(), "workersDev: false") {
			t.Fatalf("expected workersDev error in serve mode, got %v", err)
		}
		updatedCF := strings.Replace(validCF, `"example"`, `"example2"`, 1)
		write(t, d, "cloudflare.config.ts", updatedCF)
		b.Changed(filepath.Join(d, "cloudflare.config.ts"), false)
		if _, err := b.Build(); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", "")
		md := filepath.Join(d, "content", "nb", "om", "index.md")
		raw, err := os.ReadFile(md)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(md, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		b.Changed(md, false)
		if _, err := b.Build(); err != nil {
			t.Fatalf("expected cached worker config in serve mode without node: %v", err)
		}
	})

	t.Run("relative import bypasses cache", func(t *testing.T) {
		d := setup(t)
		write(t, d, "worker-helper.mjs", `export const workersDev = false;`)
		write(t, d, "cloudflare.config.ts", `import { workersDev } from "./worker-helper.mjs"; export default { worker: { name: "example", entrypoint: "worker.js", workersDev, previewUrls: false, domains: ["example.no"], assets: { notFoundHandling: "404-page", runWorkerFirst: ["/submit", "/api/*"] } } };`)
		if _, err := NewBuilder(d).Build(); err != nil {
			t.Fatal(err)
		}
		write(t, d, "worker-helper.mjs", `export const workersDev = true;`)
		if _, err := NewBuilder(d).Build(); err == nil || !strings.Contains(err.Error(), "workersDev: false") {
			t.Fatalf("expected relative import change to re-evaluate, got %v", err)
		}
	})
}

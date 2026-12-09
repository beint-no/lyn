package build

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	maxImageBytes = 500 << 10
	maxCodeBytes  = 150 << 10
)

var workerRouteRE = regexp.MustCompile(`pathname\s*===\s*["'](/api/[^"']*)["']|pathname\.startsWith\(\s*["'](/api/[^"']*)["']`)

type wranglerConfig struct {
	Main        string `json:"main"`
	WorkersDev  *bool  `json:"workers_dev"`
	PreviewURLs *bool  `json:"preview_urls"`
	Routes      []struct {
		Pattern string `json:"pattern"`
	} `json:"routes"`
	Assets struct {
		Directory      string          `json:"directory"`
		NotFound       string          `json:"not_found_handling"`
		RunWorkerFirst json.RawMessage `json:"run_worker_first"`
	} `json:"assets"`
}

// workerKeys names the settings in the configuration file's own spelling.
type workerKeys struct{ workersDev, previewURLs, assetsDir, notFound, routes, main, runWorkerFirst string }

var (
	wranglerKeys = workerKeys{`"workers_dev": false`, `"preview_urls": false`, "assets.directory", "assets.not_found_handling", "routes", "main", "assets.run_worker_first"}
	cfKeys       = workerKeys{"workersDev: false", "previewUrls: false", "assetsDirectory (wrangler.config.ts)", "assets.notFoundHandling", "domains", "entrypoint", "assets.runWorkerFirst"}
)

// cfConfigScript evaluates cloudflare.config.ts (and wrangler.config.ts for the assets directory)
// with Node's type stripping and prints the settings lyn checks in wrangler.jsonc's shape.
const cfConfigScript = `
import { existsSync } from "node:fs";
const load = async (f) => {
	if (!existsSync(f)) return {};
	let c = (await import(process.cwd() + "/" + f)).default;
	if (typeof c === "function") c = c({ mode: undefined, isPreview: false });
	return (await c) ?? {};
};
const w = (await load("cloudflare.config.ts")).worker ?? {};
const b = await load("wrangler.config.ts");
const routes = [...(w.domains ?? []), ...Object.values(w.triggers ?? {}).flat()
	.filter((t) => t && typeof t.pattern === "string").map((t) => t.pattern)];
if (typeof w.entrypoint !== "string" && w.entrypoint !== undefined) throw new Error("entrypoint must be a path string for lyn to check it");
console.log(JSON.stringify({
	main: w.entrypoint ?? "",
	workers_dev: w.workersDev ?? null,
	preview_urls: w.previewUrls ?? null,
	routes: routes.map((pattern) => ({ pattern })),
	assets: { directory: b.assetsDirectory ?? "", not_found_handling: w.assets?.notFoundHandling ?? "", run_worker_first: w.assets?.runWorkerFirst ?? null },
}));
`

// workerConfig reads cloudflare.config.ts when present, else wrangler.jsonc.
func (p *Project) workerConfig() (cfg wranglerConfig, file string, keys workerKeys, ok bool) {
	if _, err := os.Stat(filepath.Join(p.Root, "cloudflare.config.ts")); err == nil {
		file, keys = "cloudflare.config.ts", cfKeys
		cmd := exec.Command("node", "--input-type=module", "--disable-warning=ExperimentalWarning", "-e", cfConfigScript)
		cmd.Dir = p.Root
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			p.errs.add("%s: could not evaluate it with node (install Node.js and the site's npm dependencies): %v\n%s", file, err, strings.TrimSpace(stderr.String()))
			return cfg, file, keys, false
		}
		if err := json.Unmarshal(out, &cfg); err != nil {
			p.errs.add("%s: unexpected evaluation output: %v", file, err)
			return cfg, file, keys, false
		}
		return cfg, file, keys, true
	}
	file, keys = "wrangler.jsonc", wranglerKeys
	raw, err := os.ReadFile(filepath.Join(p.Root, file))
	if err != nil {
		return cfg, file, keys, false
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		p.errs.add("%s: not valid JSON (comments and trailing commas are not allowed): %v", file, err)
		return cfg, file, keys, false
	}
	return cfg, file, keys, true
}

func (p *Project) checkWorker() {
	cfg, file, k, ok := p.workerConfig()
	if !ok {
		return
	}
	if cfg.WorkersDev == nil || *cfg.WorkersDev {
		p.errs.add(`%s: set %s; the site is served only on its own domain`, file, k.workersDev)
	}
	if cfg.PreviewURLs == nil || *cfg.PreviewURLs {
		p.errs.add(`%s: set %s; preview URLs publish copies of the site on another domain`, file, k.previewURLs)
	}
	if cfg.Assets.Directory != "./public" {
		p.errs.add(`%s: %s must be "./public", where lyn writes the site`, file, k.assetsDir)
	}
	if cfg.Assets.NotFound != "404-page" {
		p.errs.add(`%s: %s must be "404-page" so unknown URLs get 404.html with status 404`, file, k.notFound)
	}
	host := strings.TrimPrefix(p.BaseURL, "https://")
	if !slices.ContainsFunc(cfg.Routes, func(r struct {
		Pattern string `json:"pattern"`
	}) bool {
		return r.Pattern == host || r.Pattern == host+"/*"
	}) {
		p.errs.add("%s: no route for %s, the baseURL host in site.yml; add it to %s", file, host, k.routes)
	}
	needed := slices.Clone(p.endpoints)
	for _, f := range p.workerScripts() {
		b, _ := os.ReadFile(f)
		for _, m := range workerRouteRE.FindAllSubmatch(b, -1) {
			needed = append(needed, string(m[1])+string(m[2]))
		}
	}
	slices.Sort(needed)
	needed = slices.Compact(needed)
	if cfg.Main == "" {
		if len(p.endpoints) > 0 {
			p.errs.add("%s: site.yml lists endpoints (%s) but there is no main Worker to answer them; add %s or remove the endpoints", file, strings.Join(p.endpoints, ", "), k.main)
		}
		return
	}
	if _, err := os.Stat(filepath.Join(p.Root, cfg.Main)); err != nil {
		p.errs.add("%s: %s %s does not exist", file, k.main, cfg.Main)
	}
	first := bytes.TrimSpace(cfg.Assets.RunWorkerFirst)
	if string(first) == "null" {
		first = nil
	}
	if string(first) == "true" {
		return
	}
	var patterns []string
	if len(first) > 0 && string(first) != "false" {
		if err := json.Unmarshal(first, &patterns); err != nil {
			p.errs.add("%s: %s must be true or a list of paths", file, k.runWorkerFirst)
			return
		}
	}
	var missing []string
	for _, n := range needed {
		if !workerFirst(patterns, n) {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		p.errs.add("%s: %s does not cover %s; a GET would get the 404 page and a form post 405 instead of reaching the Worker", file, k.runWorkerFirst, strings.Join(missing, ", "))
	}
}

func workerFirst(patterns []string, pathname string) bool {
	matched := false
	for _, pattern := range patterns {
		pattern, negative := strings.CutPrefix(pattern, "!")
		match, _ := regexp.MatchString("^"+strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*")+"$", pathname)
		if match {
			if negative {
				return false
			}
			matched = true
		}
	}
	return matched
}

func (p *Project) checkSizes() {
	check := func(name string, size int) {
		limit, what := 0, ""
		switch filepath.Ext(name) {
		case ".avif", ".svg":
			limit, what = maxImageBytes, "image"
		case ".css", ".js":
			limit, what = maxCodeBytes, "file"
		}
		if limit > 0 && size > limit {
			p.errs.add("%s: %s is %d KB, over the %d KB budget; shrink it or split it", name, what, size>>10, limit>>10)
		}
	}
	for _, r := range p.resources {
		if r.asset && r.data != nil {
			check("assets/"+r.Name, len(r.data))
		} else if fi, err := os.Stat(filepath.Join(p.Root, r.src)); err == nil {
			check(r.src, int(fi.Size()))
		}
	}
	for _, f := range p.static {
		if fi, err := os.Stat(filepath.Join(p.Root, "static", f)); err == nil {
			check("static/"+f, int(fi.Size()))
		}
	}
}

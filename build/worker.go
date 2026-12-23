package build

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	skyconfig "github.com/beint-no/sky/pkg/config"
)

const (
	maxImageBytes = 500 << 10
	maxCodeBytes  = 150 << 10
)

var workerRouteRE = regexp.MustCompile(`pathname\s*===\s*["'](/api/[^"']*)["']|pathname\.startsWith\(\s*["'](/api/[^"']*)["']`)

type workerSettings struct {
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

const (
	workerFile = "cloudflare.config.ts"
	skyFile    = "sky.toml"
)

var workerDynamicRE = regexp.MustCompile(`(?m)^\s*import\s*["']\.{1,2}/|\bfrom\s*["']\.{1,2}/|\b(?:import|require)\s*\(|\bprocess\.|["']node:`)

func workerCacheable(files ...[]byte) bool {
	for _, b := range files {
		if len(b) > 0 && workerDynamicRE.Match(b) {
			return false
		}
	}
	return true
}

func fromSkyConfig(sc *skyconfig.WorkerConfig) (workerSettings, error) {
	var cfg workerSettings
	cfg.Main = sc.Main
	cfg.WorkersDev = sc.WorkersDev
	cfg.PreviewURLs = sc.PreviewURLs
	for _, pattern := range sc.AllRoutePatterns() {
		cfg.Routes = append(cfg.Routes, struct {
			Pattern string `json:"pattern"`
		}{Pattern: pattern})
	}
	if sc.Assets != nil {
		cfg.Assets.Directory = sc.Assets.Directory
		cfg.Assets.NotFound = sc.Assets.NotFoundHandling
		if sc.Assets.RunWorkerFirst != nil {
			b, err := json.Marshal(sc.Assets.RunWorkerFirst)
			if err != nil {
				return cfg, err
			}
			cfg.Assets.RunWorkerFirst = b
		}
	}
	return cfg, nil
}

func (p *Project) workerConfig() (cfg workerSettings, file string, ok bool) {
	if _, err := os.Stat(filepath.Join(p.Root, "wrangler.jsonc")); err == nil {
		p.errs.add("wrangler.jsonc: lyn checks the Worker in %s; run npx cf migrate and delete wrangler.jsonc", workerFile)
		return cfg, workerFile, false
	}
	if skyPath := filepath.Join(p.Root, skyFile); func() bool { _, err := os.Stat(skyPath); return err == nil }() {
		sc, err := skyconfig.Load(skyPath, skyconfig.LoadOptions{})
		if err != nil {
			p.errs.add("%s: %v", skyFile, err)
			return cfg, skyFile, false
		}
		cfg, err = fromSkyConfig(sc)
		if err != nil {
			p.errs.add("%s: %v", skyFile, err)
			return cfg, skyFile, false
		}
		return cfg, skyFile, true
	}
	cf, err := os.ReadFile(filepath.Join(p.Root, workerFile))
	if err != nil {
		return cfg, workerFile, false
	}
	wr, _ := os.ReadFile(filepath.Join(p.Root, "wrangler.config.ts"))

	// Parse static cloudflare.config.ts + wrangler.config.ts natively in Go (zero Node.js).
	if workerCacheable(cf, wr) {
		sc, err := skyconfig.ParseCloudflareTS(cf, wr, skyconfig.LoadOptions{})
		if err != nil {
			p.errs.add("%s: %v", workerFile, err)
			return cfg, workerFile, false
		}
		cfg, err = fromSkyConfig(sc)
		if err != nil {
			p.errs.add("%s: %v", workerFile, err)
			return cfg, workerFile, false
		}
		return cfg, workerFile, true
	}

	// Fallback to Node only for dynamic configs (relative imports, process.env, node: builtins).
	cmd := exec.Command("node", "--input-type=module", "--disable-warning=ExperimentalWarning", "-e", cfConfigScript)
	cmd.Dir = p.Root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		p.errs.add("%s: could not evaluate dynamic config with node: %v\n%s", workerFile, err, strings.TrimSpace(stderr.String()))
		return cfg, workerFile, false
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		p.errs.add("%s: unexpected evaluation output: %v", workerFile, err)
		return cfg, workerFile, false
	}
	return cfg, workerFile, true
}

func (p *Project) checkWorker() {
	cfg, file, ok := p.workerConfig()
	if !ok {
		return
	}
	if cfg.WorkersDev == nil || *cfg.WorkersDev {
		p.errs.add(`%s: set workersDev: false; the site is served only on its own domain`, file)
	}
	if cfg.PreviewURLs == nil || *cfg.PreviewURLs {
		p.errs.add(`%s: set previewUrls: false; preview URLs publish copies of the site on another domain`, file)
	}
	if cfg.Assets.Directory != "./public" {
		if file == skyFile {
			p.errs.add(`%s: assets.directory must be "./public", where lyn writes the site`, file)
		} else {
			p.errs.add(`%s: assetsDirectory (wrangler.config.ts) must be "./public", where lyn writes the site`, file)
		}
	}
	if cfg.Assets.NotFound != "404-page" {
		p.errs.add(`%s: assets.notFoundHandling must be "404-page" so unknown URLs get 404.html with status 404`, file)
	}
	host := strings.TrimPrefix(p.BaseURL, "https://")
	if !slices.ContainsFunc(cfg.Routes, func(r struct {
		Pattern string `json:"pattern"`
	}) bool {
		return r.Pattern == host || r.Pattern == host+"/*"
	}) {
		p.errs.add("%s: no route for %s, the baseURL host in site.yml; add it to domains", file, host)
	}
	needed := slices.Clone(p.endpoints)
	for _, s := range p.workerScripts() {
		for _, m := range workerRouteRE.FindAllSubmatch(s.data, -1) {
			needed = append(needed, string(m[1])+string(m[2]))
		}
	}
	slices.Sort(needed)
	needed = slices.Compact(needed)
	if cfg.Main == "" {
		if len(p.endpoints) > 0 {
			p.errs.add("%s: site.yml lists endpoints (%s) but there is no main Worker to answer them; add entrypoint or remove the endpoints", file, strings.Join(p.endpoints, ", "))
		}
		return
	}
	if _, err := os.Stat(filepath.Join(p.Root, cfg.Main)); err != nil {
		p.errs.add("%s: entrypoint %s does not exist", file, cfg.Main)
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
			p.errs.add("%s: assets.runWorkerFirst must be true or a list of paths", file)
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
		p.errs.add("%s: assets.runWorkerFirst does not cover %s; a GET would get the 404 page and a form post 405 instead of reaching the Worker", file, strings.Join(missing, ", "))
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

func stampSize(stamp string) (int, bool) {
	before, _, ok := strings.Cut(stamp, ":")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(before)
	return n, err == nil
}

func sizeLimit(name string) (int, string) {
	switch filepath.Ext(name) {
	case ".avif", ".svg":
		return maxImageBytes, "image"
	case ".css", ".js":
		return maxCodeBytes, "file"
	}
	return 0, ""
}

func (p *Project) checkSizes() {
	check := func(name string, size int) {
		limit, what := sizeLimit(name)
		if limit > 0 && size > limit {
			p.errs.add("%s: %s is %d KB, over the %d KB budget; shrink it or split it", name, what, size>>10, limit>>10)
		}
	}
	for _, r := range p.resources {
		if limit, _ := sizeLimit(r.src); limit == 0 {
			continue
		}
		if r.asset && r.data != nil {
			check("assets/"+r.Name, len(r.data))
		} else if size, ok := stampSize(r.stamp); ok {
			check(r.src, size)
		} else if fi, err := os.Stat(filepath.Join(p.Root, r.src)); err == nil {
			check(r.src, int(fi.Size()))
		}
	}
	for i, f := range p.static {
		if limit, _ := sizeLimit(f); limit == 0 {
			continue
		}
		if size, ok := stampSize(p.staticStamps[i]); ok {
			check("static/"+f, size)
		} else if fi, err := os.Stat(filepath.Join(p.Root, "static", f)); err == nil {
			check("static/"+f, int(fi.Size()))
		}
	}
}

package build

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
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

const workerFile = "cloudflare.config.ts"

var workerDynamicRE = regexp.MustCompile(`(?m)^\s*import\s*["']\.{1,2}/|\bfrom\s*["']\.{1,2}/|\b(?:import|require)\s*\(|\bprocess\.|["']node:`)

func workerCacheable(files ...[]byte) bool {
	for _, b := range files {
		if len(b) > 0 && workerDynamicRE.Match(b) {
			return false
		}
	}
	return true
}

func workerCacheKey(cf, wr []byte, hasWr bool) string {
	buf := make([]byte, 0, len(cfConfigScript)+len(cf)+len(wr)+32)
	buf = binary.AppendUvarint(buf, uint64(len(cfConfigScript)))
	buf = append(buf, cfConfigScript...)
	buf = binary.AppendUvarint(buf, uint64(len(cf)))
	buf = append(buf, cf...)
	if hasWr {
		buf = append(buf, 1)
		buf = binary.AppendUvarint(buf, uint64(len(wr)))
		buf = append(buf, wr...)
	} else {
		buf = append(buf, 0)
	}
	sum := sum128(buf)
	return "worker:" + hex.EncodeToString(sum[:])
}

func (p *Project) workerConfig() (cfg workerSettings, ok bool) {
	if _, err := os.Stat(filepath.Join(p.Root, "wrangler.jsonc")); err == nil {
		p.errs.add("wrangler.jsonc: lyn checks the Worker in %s; run npx cf migrate and delete wrangler.jsonc", workerFile)
		return cfg, false
	}
	cf, err := os.ReadFile(filepath.Join(p.Root, workerFile))
	if err != nil {
		return cfg, false
	}
	wr, wrErr := os.ReadFile(filepath.Join(p.Root, "wrangler.config.ts"))
	hasWr := wrErr == nil
	eval := func() ([]byte, error) {
		cmd := exec.Command("node", "--input-type=module", "--disable-warning=ExperimentalWarning", "-e", cfConfigScript)
		cmd.Dir = p.Root
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("could not evaluate it with node (install Node.js and the site's npm dependencies): %v\n%s", err, strings.TrimSpace(stderr.String()))
		}
		var check workerSettings
		if err := json.Unmarshal(out, &check); err != nil {
			return nil, fmt.Errorf("unexpected evaluation output: %v", err)
		}
		return out, nil
	}
	var out []byte
	if p.cache != nil && workerCacheable(cf, wr) {
		key := workerCacheKey(cf, wr, hasWr)
		if p.cache.workerKey == key && (p.cache.scan == nil || p.cache.scan.partial) {
			out = p.cache.workerOut
		} else {
			compute := eval
			if p.cache.workerKey == key {
				cached := p.cache.workerOut
				compute = func() ([]byte, error) { return cached, nil }
			}
			out, err = p.cache.scan.derived(key, compute)
			if err == nil {
				p.cache.workerKey, p.cache.workerOut = key, out
			}
		}
	} else {
		out, err = eval()
	}
	if err != nil {
		p.errs.add("%s: %v", workerFile, err)
		return cfg, false
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		p.errs.add("%s: unexpected evaluation output: %v", workerFile, err)
		return cfg, false
	}
	return cfg, true
}

func (p *Project) checkWorker() {
	cfg, ok := p.workerConfig()
	file := workerFile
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
		p.errs.add(`%s: assetsDirectory (wrangler.config.ts) must be "./public", where lyn writes the site`, file)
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

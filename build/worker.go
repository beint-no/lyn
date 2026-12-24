package build

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/beint-no/sky/pkg/config"
)

const (
	maxImageBytes = 500 << 10
	maxCodeBytes  = 150 << 10
)

var workerRouteRE = regexp.MustCompile(`pathname\s*===\s*["'](/api/[^"']*)["']|pathname\.startsWith\(\s*["'](/api/[^"']*)["']`)

const workerFile = "sky.toml"

func (p *Project) checkWorker() {
	for _, old := range []string{"cloudflare.config.ts", "wrangler.jsonc", "wrangler.toml"} {
		if _, err := os.Stat(filepath.Join(p.Root, old)); err == nil {
			p.errs.add("%s: lyn checks the Worker in %s; move the configuration there and delete %s", old, workerFile, old)
			return
		}
	}
	path := filepath.Join(p.Root, workerFile)
	if _, err := os.Stat(path); err != nil {
		return
	}
	cfg, err := config.Load(path)
	if err != nil {
		p.errs.add("%s: %s", workerFile, strings.TrimPrefix(err.Error(), workerFile+": "))
		return
	}
	if cfg.WorkersDev == nil || *cfg.WorkersDev {
		p.errs.add("%s: set workers_dev = false; the site is served only on its own domain", workerFile)
	}
	if cfg.PreviewURLs == nil || *cfg.PreviewURLs {
		p.errs.add("%s: set preview_urls = false; preview URLs publish copies of the site on another domain", workerFile)
	}
	assets := cfg.Assets
	if assets == nil {
		assets = &config.AssetsConfig{}
	}
	if assets.Directory != "./public" {
		p.errs.add(`%s: assets.directory must be "./public", where lyn writes the site`, workerFile)
	}
	if assets.NotFoundHandling != "404-page" {
		p.errs.add(`%s: assets.not_found_handling must be "404-page" so unknown URLs get 404.html with status 404`, workerFile)
	}
	host := strings.TrimPrefix(p.BaseURL, "https://")
	routes := cfg.AllRoutePatterns()
	if !slices.Contains(routes, host) && !slices.Contains(routes, host+"/*") {
		p.errs.add("%s: no route for %s, the baseURL host in site.yml; add it to domains", workerFile, host)
	}
	if cfg.Main == "" {
		if len(p.endpoints) > 0 {
			p.errs.add("%s: site.yml lists endpoints (%s) but there is no main Worker to answer them; add main or remove the endpoints", workerFile, strings.Join(p.endpoints, ", "))
		}
		return
	}
	if _, err := os.Stat(cfg.MainAbs()); err != nil {
		p.errs.add("%s: main %s does not exist", workerFile, cfg.Main)
	}
	needed := slices.Clone(p.endpoints)
	for _, s := range p.workerScripts() {
		for _, m := range workerRouteRE.FindAllSubmatch(s.data, -1) {
			needed = append(needed, string(m[1])+string(m[2]))
		}
	}
	slices.Sort(needed)
	missing := slices.DeleteFunc(slices.Compact(needed), assets.RunWorkerFirst.Matches)
	if len(missing) > 0 {
		p.errs.add("%s: assets.run_worker_first does not cover %s; a GET would get the 404 page and a form post 405 instead of reaching the Worker", workerFile, strings.Join(missing, ", "))
	}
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

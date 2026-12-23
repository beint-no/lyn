package build

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"mime"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beint-no/lyn/yamlite"
)

type Project struct {
	Root           string
	Out            string
	BaseURL        string
	Title          string
	Languages      []*Language
	Sites          []*Site
	pages          Pages
	params         *yamlite.Map
	data           *yamlite.Map
	i18n           map[string]map[string]string
	i18nKeys       []string
	i18nIDs        map[string]int
	i18nLines      map[string]string
	maps           []*yamlite.Map
	assets         map[string]*Resource
	resources      []*Resource
	static         []string
	endpoints      []string
	thirdParty     []string
	tpl            *templates
	errs           *errorList
	renderErrs     atomic.Int32
	configHash     uint64
	mapRoots       []*yamlite.Map
	staticStamps   []string
	outExisted     bool
	dataFiles      []string
	pageParams     map[string]string
	toolParams     map[string]string
	cache          *ContentCache
	hints          map[string]bool
	staticOnce     sync.Once
	awaitMu        sync.Mutex
	staticIdx      map[string]struct{}
	outputs        map[string]*output
	fmOnce         sync.Once
	fmSrc          map[*byte]srcMark
	pathOnce       sync.Once
	pathList       []string
	pathHints      sync.Map
	staticSizes    sync.Map
	svgMu          sync.Mutex
	svgRes         map[string]string
	readKeys       []readKeys
	headersLoaded  bool
	headersOK      bool
	headersRaw     []byte
	workerJSLoaded bool
	workerJS       []workerScript
}

type readKeys struct {
	once sync.Once
	keys []string
}

func (p *Project) readKey(x uint64) string {
	rk := &p.readKeys[x>>32]
	rk.once.Do(func() {
		m := p.maps[x>>32]
		rk.keys = make([]string, len(m.Keys))
		for i, k := range m.Keys {
			rk.keys[i] = m.Path + "\x00" + k
		}
	})
	return rk.keys[uint32(x)]
}

var segmentRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var i18nKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func readYAML(p *Project, rel string) (*yamlite.Map, error) {
	b, err := os.ReadFile(filepath.Join(p.Root, rel))
	if err != nil {
		return nil, err
	}
	return yamlite.Parse(rel, b, 1)
}

func (p *Project) trackMap(root any, path string) {
	yamlite.Walk(root, func(x *yamlite.Map) {
		x.ID = int32(len(p.maps))
		x.Track()
		p.maps = append(p.maps, x)
	})
	var setPaths func(v any, prefix string)
	setPaths = func(v any, prefix string) {
		switch t := v.(type) {
		case *yamlite.Map:
			t.Path = prefix
			for i, k := range t.Keys {
				setPaths(t.Vals[i], prefix+"."+k)
			}
		case []any:
			for i, c := range t {
				setPaths(c, fmt.Sprintf("%s[%d]", prefix, i))
			}
		}
	}
	setPaths(root, path)
	switch t := root.(type) {
	case *yamlite.Map:
		p.mapRoots = append(p.mapRoots, t)
	case []any:
		yamlite.Walk(t, func(x *yamlite.Map) {
			if strings.Count(x.Path, "[") == 1 && strings.HasSuffix(x.Path, "]") {
				p.mapRoots = append(p.mapRoots, x)
			}
		})
	}
}

func expectKeys(m *yamlite.Map, file string, allowed ...string) error {
	for i, k := range m.Keys {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("%s:%d: unknown key %q%s (allowed: %s)", file, m.Lines[i], k, suggest(k, allowed), strings.Join(allowed, ", "))
		}
	}
	return nil
}

func str(m *yamlite.Map, key, file string, required bool) (string, error) {
	v, ok := m.Peek(key)
	if !ok {
		if required {
			return "", fmt.Errorf("%s: missing required key %q", file, key)
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s:%d: %q must be a string", file, m.Lines[m.Find(key)], key)
	}
	if strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("%s:%d: %q must not be empty", file, m.Lines[m.Find(key)], key)
	}
	return s, nil
}

func Load(root string) (*Project, error) {
	return LoadWith(root, &ContentCache{}, nil)
}

func LoadWith(root string, cache *ContentCache, hints map[string]bool) (*Project, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	p := &Project{Root: root, Out: filepath.Join(root, "public"), errs: &errorList{root: root}, i18nIDs: map[string]int{}, i18nLines: map[string]string{}, cache: cache, hints: hints}
	if err := p.loadConfig(); err != nil {
		return nil, err
	}
	if err := p.loadData(); err != nil {
		return nil, err
	}
	if err := p.loadI18n(); err != nil {
		return nil, err
	}
	if err := p.loadContent(); err != nil {
		return nil, err
	}
	if err := p.loadAssets(); err != nil {
		return nil, err
	}
	if err := p.loadStatic(); err != nil {
		return nil, err
	}
	if err := p.buildMenus(); err != nil {
		return nil, err
	}
	if err := p.loadTemplates(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Project) loadConfig() error {
	const file = "site.yml"
	raw, err := os.ReadFile(filepath.Join(p.Root, file))
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	p.configHash = sum64(raw)
	m, err := yamlite.Parse(file, raw, 1)
	if err != nil {
		return err
	}
	if err := expectKeys(m, file, "baseURL", "title", "languages", "params", "pageParams", "toolParams", "endpoints", "externalHosts"); err != nil {
		return err
	}
	if p.BaseURL, err = str(m, "baseURL", file, true); err != nil {
		return err
	}
	if !strings.HasPrefix(p.BaseURL, "https://") || !strings.HasSuffix(p.BaseURL, "/") || strings.Count(p.BaseURL, "/") != 3 {
		return fmt.Errorf("%s: baseURL must look like https://example.com/", file)
	}
	p.BaseURL = strings.TrimSuffix(p.BaseURL, "/")
	if p.Title, err = str(m, "title", file, true); err != nil {
		return err
	}
	if v, ok := m.Peek("params"); ok {
		pm, ok := v.(*yamlite.Map)
		if !ok {
			return fmt.Errorf("%s: params must be a mapping", file)
		}
		p.params = pm
	} else {
		p.params = yamlite.NewMap()
	}
	p.trackMap(p.params, "params")
	p.pageParams = map[string]string{}
	p.toolParams = map[string]string{}
	for _, kind := range []string{"pageParams", "toolParams"} {
		v, ok := m.Peek(kind)
		if !ok {
			continue
		}
		pm, ok := v.(*yamlite.Map)
		if !ok {
			return fmt.Errorf("%s: %s must map each custom front matter key to a type", file, kind)
		}
		for i, k := range pm.Keys {
			t, _ := pm.Vals[i].(string)
			switch t {
			case "string", "bool", "int", "list", "map":
			default:
				return fmt.Errorf("%s:%d: %s.%s must be one of string, bool, int, list, map", file, pm.Lines[i], kind, k)
			}
			if slices.Contains(pageKeys, k) {
				return fmt.Errorf("%s:%d: %s.%s is a built-in front matter key", file, pm.Lines[i], kind, k)
			}
			if _, dup := p.pageParams[k]; dup {
				return fmt.Errorf("%s:%d: %s is declared in both pageParams and toolParams", file, pm.Lines[i], k)
			}
			if kind == "pageParams" {
				p.pageParams[k] = t
			} else {
				p.toolParams[k] = t
			}
		}
	}
	if v, ok := m.Peek("endpoints"); ok {
		list, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: endpoints must be a list of paths", file)
		}
		for _, e := range list {
			s, ok := e.(string)
			if !ok || !strings.HasPrefix(s, "/") {
				return fmt.Errorf("%s: endpoint %v must be a path starting with /", file, e)
			}
			p.endpoints = append(p.endpoints, s)
		}
	}
	if v, ok := m.Peek("externalHosts"); ok {
		list, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: externalHosts must be a list of host names", file)
		}
		for _, e := range list {
			s, ok := e.(string)
			if !ok || !validHost(s) || s != strings.ToLower(s) || slices.Contains(p.thirdParty, s) {
				return fmt.Errorf("%s: externalHosts entry %v must be a lowercase host name such as www.example.com, listed once", file, e)
			}
			p.thirdParty = append(p.thirdParty, s)
		}
	}
	lv, ok := m.Peek("languages")
	list, isList := lv.([]any)
	if !ok || !isList || len(list) == 0 {
		return fmt.Errorf("%s: languages must be a non-empty list", file)
	}
	for i, item := range list {
		lm, ok := item.(*yamlite.Map)
		if !ok {
			return fmt.Errorf("%s: languages[%d] must be a mapping", file, i)
		}
		if err := expectKeys(lm, file, "code", "locale", "label", "title", "menus"); err != nil {
			return err
		}
		l := &Language{Weight: i}
		if l.Code, err = str(lm, "code", file, true); err != nil {
			return err
		}
		if !segmentRE.MatchString(l.Code) {
			return fmt.Errorf("%s: language code %q must be lowercase ASCII", file, l.Code)
		}
		if l.Locale, err = str(lm, "locale", file, true); err != nil {
			return err
		}
		if l.Label, err = str(lm, "label", file, len(list) > 1); err != nil {
			return err
		}
		if l.Title, err = str(lm, "title", file, false); err != nil {
			return err
		}
		if l.Title == "" {
			l.Title = p.Title
		}
		if i > 0 {
			l.Prefix = "/" + l.Code
		}
		site := &Site{Title: l.Title, BaseURL: p.BaseURL, Language: l, project: p, byPath: map[string]*Page{}}
		l.site = site
		site.Params = p.params
		menus := yamlite.NewMap()
		if v, ok := lm.Peek("menus"); ok {
			mm, ok := v.(*yamlite.Map)
			if !ok {
				return fmt.Errorf("%s: languages[%d].menus must be a mapping", file, i)
			}
			menus = mm
		}
		site.Menus = menus
		p.Languages = append(p.Languages, l)
		p.Sites = append(p.Sites, site)
	}
	return nil
}

func (p *Project) loadI18n() error {
	p.i18n = map[string]map[string]string{}
	keys := map[string][]string{}
	lines := map[string]string{}
	if len(p.Languages) == 1 {
		if _, err := os.Stat(filepath.Join(p.Root, "i18n")); err == nil {
			return fmt.Errorf("i18n/: translations are only for multilingual sites; write the text in the template, or in params when several templates share it, and delete i18n/")
		}
	}
	for _, l := range p.Languages {
		rel := filepath.Join("i18n", l.Code+".yml")
		m, err := readYAML(p, rel)
		if errors.Is(err, fs.ErrNotExist) {
			if len(p.Languages) > 1 {
				return fmt.Errorf("%s is missing; every language needs a translation file", rel)
			}
			p.i18n[l.Code] = map[string]string{}
			continue
		}
		if err != nil {
			return err
		}
		t := map[string]string{}
		for i, k := range m.Keys {
			s, ok := m.Vals[i].(string)
			if !ok {
				return fmt.Errorf("%s:%d: translation %q must be a string", rel, m.Lines[i], k)
			}
			if !i18nKeyRE.MatchString(k) {
				return fmt.Errorf("%s:%d: translation key %q must be snake_case", rel, m.Lines[i], k)
			}
			t[k] = s
			keys[k] = append(keys[k], l.Code)
			lines[l.Code+":"+k] = fmt.Sprintf("%s:%d", rel, m.Lines[i])
			if _, ok := p.i18nIDs[k]; !ok {
				p.i18nIDs[k] = len(p.i18nKeys)
				p.i18nKeys = append(p.i18nKeys, k)
				p.i18nLines[k] = fmt.Sprintf("%s:%d", rel, m.Lines[i])
			}
		}
		p.i18n[l.Code] = t
	}
	for k, langs := range keys {
		if len(langs) != len(p.Languages) {
			var missing []string
			for _, l := range p.Languages {
				if !slices.Contains(langs, l.Code) {
					missing = append(missing, l.Code)
				}
			}
			p.errs.add("i18n: key %q is missing in %s", k, strings.Join(missing, ", "))
		}
	}
	for _, k := range p.i18nKeys {
		first := p.Languages[0].Code
		want := strings.Join(formatVerbs(p.i18n[first][k]), " ")
		for _, l := range p.Languages[1:] {
			v, ok := p.i18n[l.Code][k]
			if !ok {
				continue
			}
			if got := strings.Join(formatVerbs(v), " "); got != want {
				p.errs.add("%s: translation %q has format verbs [%s] but [%s] in %s; use the same verbs in every language", lines[l.Code+":"+k], k, got, want, first)
			}
		}
	}
	return nil
}

var verbRE = regexp.MustCompile(`%(?:\[\d+\])?[-+#0]*\d*(?:\.\d+)?[sdvqfxXeEgGtc%]`)

func formatVerbs(s string) []string {
	var out []string
	for _, v := range verbRE.FindAllString(s, -1) {
		if v != "%%" {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

type parsedPage struct {
	configHash    uint64
	locale        string
	prefix        string
	key           string
	kind          string
	path          string
	relPermalink  string
	title         string
	seoTitle      string
	description   string
	summary       string
	layout        string
	date          time.Time
	lastmod       time.Time
	weight        int
	noIndex       bool
	params        *yamlite.Map
	toolParams    *yamlite.Map
	translationOf string
	ownLastmod    bool
	ownDate       bool
	body          []byte
	bodyLine      int
	metaHash      uint64
	bodyHash      uint64
	titleKey      []byte
}

type rawPage struct {
	lang   *Language
	dir    string
	file   string
	branch bool
	src    []byte
	res    []resFile
	parsed *parsedPage
	orig   *rawPage
}

type resFile struct {
	name  string
	stamp string
}

type langScan struct {
	bundles map[string]*rawPage
	files   []string
	stamps  map[string]string
	errs    []string
}

type ContentCache struct {
	scans     map[string]*langScan
	prevScan  *scanCache
	scan      *scanState
	workerKey string
	workerOut []byte
}

func (p *Project) scanLang(l *Language, base string, ss *scanState) (*langScan, error) {
	sc := &langScan{bundles: map[string]*rawPage{}, stamps: map[string]string{}}
	var mu sync.Mutex
	errf := func(format string, args ...any) {
		mu.Lock()
		sc.errs = append(sc.errs, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	key := func(rel string) string { return path.Join("content", l.Code, rel) }
	list := func(rel string) ([]fs.DirEntry, error) {
		return ss.readDir(key(rel), filepath.Join(base, filepath.FromSlash(rel)))
	}
	err := walkParallel(list, func(rel string, d fs.DirEntry) error {
		name := d.Name()
		if d.IsDir() {
			if !segmentRE.MatchString(name) {
				errf("content/%s/%s: folder names must be lowercase ASCII words separated by hyphens", l.Code, rel)
			}
			return nil
		}
		dir := path.Dir(rel)
		if dir == "." {
			dir = ""
		}
		switch name {
		case "index.md", "_index.md":
			src, err := ss.readFile(key(rel), filepath.Join(base, filepath.FromSlash(rel)))
			if err != nil {
				return err
			}
			rp := &rawPage{lang: l, dir: dir, file: path.Join("content", l.Code, rel), branch: name == "_index.md", src: src}
			mu.Lock()
			if prev, dup := sc.bundles[dir]; dup {
				sc.errs = append(sc.errs, fmt.Sprintf("%s and %s: a folder has either index.md or _index.md, not both", prev.file, rp.file))
			}
			sc.bundles[dir] = rp
			mu.Unlock()
		default:
			if strings.HasSuffix(name, ".md") {
				errf("content/%s/%s: content must be index.md (page) or _index.md (section) inside its own folder", l.Code, rel)
				return nil
			}
			stamp := ""
			if fi, err := d.Info(); err == nil {
				stamp = scanStamp(fi)
			}
			mu.Lock()
			sc.files = append(sc.files, rel)
			sc.stamps[rel] = stamp
			mu.Unlock()
		}
		return nil
	})
	slices.Sort(sc.files)
	return sc, err
}

func (p *Project) applyHints(old *langScan, l *Language, base string) *langScan {
	sc := &langScan{bundles: make(map[string]*rawPage, len(old.bundles)), files: old.files, stamps: old.stamps, errs: old.errs}
	maps.Copy(sc.bundles, old.bundles)
	copied := false
	for abs := range p.hints {
		rel, err := filepath.Rel(base, abs)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		rel = filepath.ToSlash(rel)
		name := path.Base(rel)
		dir := path.Dir(rel)
		if dir == "." {
			dir = ""
		}
		if name == "index.md" || name == "_index.md" {
			rp, ok := sc.bundles[dir]
			if !ok || rp.file != path.Join("content", l.Code, rel) {
				return nil
			}
			src, err := os.ReadFile(abs)
			if err != nil {
				return nil
			}
			n := *rp
			n.src = src
			n.parsed = nil
			sc.bundles[dir] = &n
			continue
		}
		if _, ok := sc.stamps[rel]; !ok {
			return nil
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return nil
		}
		if !copied {
			sc.stamps = make(map[string]string, len(old.stamps))
			maps.Copy(sc.stamps, old.stamps)
			copied = true
		}
		sc.stamps[rel] = scanStamp(fi)
	}
	return sc
}

func (p *Project) loadContent() error {
	var raws []*rawPage
	if p.cache.scans == nil {
		p.cache.scans = map[string]*langScan{}
	}
	ss := newScanState(p.cache.prevScan)
	p.cache.scan = ss
	for _, l := range p.Languages {
		base := filepath.Join(p.Root, "content", l.Code)
		var sc *langScan
		if old := p.cache.scans[l.Code]; old != nil && p.hints != nil {
			sc = p.applyHints(old, l, base)
			ss.partial = true
		}
		if sc == nil {
			if _, err := os.Stat(base); err != nil {
				return fmt.Errorf("content/%s/ is missing", l.Code)
			}
			var err error
			sc, err = p.scanLang(l, base, ss)
			if err != nil {
				return err
			}
		}
		p.cache.scans[l.Code] = sc
		for _, e := range sc.errs {
			p.errs.add("%s", e)
		}
		bundles := make(map[string]*rawPage, len(sc.bundles))
		for k, v := range sc.bundles {
			n := *v
			n.lang = l
			n.orig = v
			bundles[k] = &n
		}
		files, stamps := sc.files, sc.stamps
		for _, f := range files {
			dir := path.Dir(f)
			if dir == "." {
				dir = ""
			}
			owner := ""
			found := false
			for d := dir; ; d = parentDir(d) {
				if b, ok := bundles[d]; ok {
					if !b.branch || d == dir {
						owner, found = d, true
					}
					break
				}
				if d == "" {
					break
				}
			}
			if !found {
				p.errs.add("content/%s/%s: file does not belong to a page bundle", l.Code, f)
				continue
			}
			b := bundles[owner]
			resName := strings.TrimPrefix(strings.TrimPrefix(f, owner), "/")
			p.checkFileName("content/"+l.Code+"/"+f, resName)
			b.res = append(b.res, resFile{resName, stamps[f]})
		}
		if _, ok := bundles[""]; !ok {
			return fmt.Errorf("content/%s/_index.md (the home page) is missing", l.Code)
		}
		for dir, b := range bundles {
			if dir == "" {
				continue
			}
			parent := parentDir(dir)
			pb, ok := bundles[parent]
			for !ok {
				p.errs.add("content/%s/%s/: folder has pages but no _index.md, so /%s/ would be a 404", l.Code, parent, parent)
				parent = parentDir(parent)
				pb, ok = bundles[parent]
			}
			if !pb.branch {
				p.errs.add("%s: a page bundle (index.md) cannot contain other pages; make it a section with _index.md", pb.file)
			}
			raws = append(raws, b)
		}
		raws = append(raws, bundles[""])
	}
	slices.SortFunc(raws, func(a, b *rawPage) int {
		return cmp.Or(cmp.Compare(a.lang.Weight, b.lang.Weight), cmp.Compare(a.dir, b.dir))
	})
	pages := make(Pages, len(raws))
	var wg sync.WaitGroup
	var next atomic.Int64
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for i := int(next.Add(1) - 1); i < len(raws); i = int(next.Add(1) - 1) {
				pg, err := p.parsePage(raws[i])
				if err != nil {
					p.errs.add("%v", err)
					continue
				}
				pages[i] = pg
			}
		})
	}
	wg.Wait()
	if err := p.errs.err(); err != nil {
		return err
	}
	p.pages = pages
	for i, pg := range pages {
		pg.idx = int32(i)
		s := pg.Lang.site
		pg.site = s
		s.byPath[pg.Path] = pg
		s.Pages = append(s.Pages, pg)
	}
	for _, s := range p.Sites {
		s.Home = s.byPath["/"]
		for _, pg := range s.Pages {
			if pg.Path == "/" {
				continue
			}
			parent := s.byPath[parentPath(pg.Path)]
			pg.Parent = parent
			parent.Children = append(parent.Children, pg)
		}
		for _, pg := range s.Pages {
			sortPages(pg.Children)
		}
		var settle func(pg *Page) (time.Time, time.Time)
		settle = func(pg *Page) (time.Time, time.Time) {
			date, last := pg.Date, pg.Lastmod
			for _, c := range pg.Children {
				cd, cl := settle(c)
				if cd.After(date) && pg.Date.IsZero() {
					date = cd
				}
				if cl.After(last) {
					last = cl
				}
			}
			if pg.Kind == "section" || pg.Kind == "home" {
				if pg.Date.IsZero() {
					pg.Date = date
				}
				if !pg.ownLastmod {
					pg.Lastmod = last
				}
			}
			return pg.Date, pg.Lastmod
		}
		settle(s.Home)
		sortPages(s.Pages)
	}
	byPath := map[string]Pages{}
	defaultSite := p.Sites[0]
	for _, pg := range pages {
		pg.group = pg.Path
		if pg.translationOf != "" {
			target := normalizePagePath(nil, pg.translationOf)
			switch {
			case pg.Lang == p.Languages[0]:
				p.errs.add("%s: translationOf is only for pages in other languages than %s", pg.File, p.Languages[0].Code)
			case target == pg.Path:
				p.errs.add("%s: translationOf %s is the page's own path; remove it, same paths are linked automatically", pg.File, pg.translationOf)
			case defaultSite.byPath[target] == nil:
				p.errs.add("%s: translationOf %s is not a %s page", pg.File, pg.translationOf, p.Languages[0].Code)
			default:
				pg.group = target
			}
		}
		byPath[pg.group] = append(byPath[pg.group], pg)
	}
	for key, group := range byPath {
		seen := map[*Language]*Page{}
		for _, pg := range group {
			if other, dup := seen[pg.Lang]; dup {
				p.errs.add("%s and %s are both the %s translation of %s", other.File, pg.File, pg.Lang.Code, key)
			}
			seen[pg.Lang] = pg
		}
	}
	for _, group := range byPath {
		if len(group) < 2 {
			continue
		}
		for _, pg := range group {
			for _, o := range group {
				if o != pg {
					pg.Translations = append(pg.Translations, o)
				}
			}
		}
	}
	for _, s := range p.Sites {
		nf := &Page{idx: -1, key: "404:" + s.Language.Code, Kind: "404", Lang: s.Language, Path: "/404.html", RelPermalink: s.Language.Prefix + "/404.html", Title: "404", site: s, Params: yamlite.NewMap(), NoIndex: true}
		nf.Parent = s.Home
		s.notFound = nf
	}
	return nil
}

func parentDir(d string) string {
	i := strings.LastIndexByte(d, '/')
	if i < 0 {
		return ""
	}
	return d[:i]
}

func parentPath(p string) string {
	t := strings.TrimSuffix(p, "/")
	i := strings.LastIndexByte(t, '/')
	return t[:i+1]
}

func sortPages(ps Pages) {
	if len(ps) < 2 {
		return
	}
	slices.SortStableFunc(ps, func(a, b *Page) int {
		wa, wb := a.Weight, b.Weight
		if wa == 0 {
			wa = 1 << 30
		}
		if wb == 0 {
			wb = 1 << 30
		}
		return cmp.Or(cmp.Compare(wa, wb), b.Date.Compare(a.Date), bytes.Compare(a.titleKey, b.titleKey), cmp.Compare(a.Path, b.Path))
	})
}

var pageKeys = []string{"title", "seoTitle", "description", "summary", "layout", "date", "lastmod", "weight", "noindex", "translationOf"}

var emptyMap = yamlite.NewMap()

func cloneParams(m *yamlite.Map) *yamlite.Map {
	if m == nil {
		return yamlite.NewMap()
	}
	return m.Clone()
}

func (p *Project) parsePage(r *rawPage) (*Page, error) {
	pp := r.parsed
	if pp == nil || pp.configHash != p.configHash || pp.locale != r.lang.Locale || pp.prefix != r.lang.Prefix {
		var err error
		pp, err = p.parseRawPage(r)
		if err != nil {
			return nil, err
		}
		if r.orig != nil {
			r.orig.parsed = pp
		}
	}
	pg := &Page{
		key:           pp.key,
		Kind:          pp.kind,
		Lang:          r.lang,
		Path:          pp.path,
		Dir:           r.dir,
		File:          r.file,
		RelPermalink:  pp.relPermalink,
		Title:         pp.title,
		SeoTitle:      pp.seoTitle,
		Description:   pp.description,
		Summary:       pp.summary,
		Layout:        pp.layout,
		Date:          pp.date,
		Lastmod:       pp.lastmod,
		Weight:        pp.weight,
		NoIndex:       pp.noIndex,
		Params:        cloneParams(pp.params),
		toolParams:    pp.toolParams,
		translationOf: pp.translationOf,
		ownLastmod:    pp.ownLastmod,
		ownDate:       pp.ownDate,
		body:          pp.body,
		bodyLine:      pp.bodyLine,
		metaHash:      pp.metaHash,
		bodyHash:      pp.bodyHash,
		titleKey:      pp.titleKey,
	}
	if len(r.res) > 0 {
		slices.SortFunc(r.res, func(a, b resFile) int { return strings.Compare(a.name, b.name) })
		pg.Resources = make([]*Resource, len(r.res))
		dirPrefix := path.Dir(r.file) + "/"
		for i, rf := range r.res {
			name := rf.name
			pg.Resources[i] = &Resource{Name: name, page: pg, src: dirPrefix + name, RelPermalink: pg.RelPermalink + name, MediaType: mediaType(name), stamp: rf.stamp}
		}
	}
	return pg, nil
}

func (p *Project) parseRawPage(r *rawPage) (*parsedPage, error) {
	src := r.src
	fmRaw, body, ok := yamlite.SplitFrontMatter(src)
	if !ok {
		return nil, fmt.Errorf("%s: front matter (--- ... ---) is required", r.file)
	}
	m, err := yamlite.Parse(r.file, fmRaw, 2)
	if err != nil {
		return nil, err
	}
	var params, tool *yamlite.Map
	for i, k := range m.Keys {
		if slices.Contains(pageKeys, k) {
			continue
		}
		typ, ok := p.pageParams[k]
		isTool := false
		if !ok {
			typ, isTool = p.toolParams[k]
			ok = isTool
		}
		if !ok {
			return nil, fmt.Errorf("%s:%d: unknown front matter key %q%s; declare custom keys under pageParams (for templates) or toolParams (for external tools) in site.yml", r.file, m.Lines[i], k, suggest(k, append(append(slices.Clone(pageKeys), keysOf(p.pageParams)...), keysOf(p.toolParams)...)))
		}
		v := m.Vals[i]
		good := false
		switch typ {
		case "string":
			_, good = v.(string)
		case "bool":
			_, good = v.(bool)
		case "int":
			_, good = v.(int)
		case "list":
			_, good = v.([]any)
		case "map":
			_, good = v.(*yamlite.Map)
		}
		if !good {
			return nil, fmt.Errorf("%s:%d: %s must be a %s (declared in site.yml)", r.file, m.Lines[i], k, typ)
		}
		if isTool {
			if tool == nil {
				tool = yamlite.NewMap()
			}
			tool.Set(k, v, m.Lines[i])
		} else {
			if params == nil {
				params = yamlite.NewMap()
			}
			params.Set(k, v, m.Lines[i])
		}
	}
	if tool == nil {
		tool = emptyMap
	}
	pp := &parsedPage{
		configHash: p.configHash,
		locale:     r.lang.Locale,
		prefix:     r.lang.Prefix,
		body:       body,
		bodyLine:   bytes.Count(src[:len(src)-len(body)], []byte("\n")) + 1,
		metaHash:   sum64(fmRaw) ^ sumString64(r.file),
		bodyHash:   sum64(body),
		params:     params,
		toolParams: tool,
	}
	switch {
	case r.dir == "":
		pp.kind, pp.path = "home", "/"
	case r.branch:
		pp.kind, pp.path = "section", "/"+r.dir+"/"
	default:
		pp.kind, pp.path = "page", "/"+r.dir+"/"
	}
	pp.relPermalink = r.lang.Prefix + pp.path
	pp.key = r.lang.Code + ":" + pp.path
	if pp.title, err = str(m, "title", r.file, true); err != nil {
		return nil, err
	}
	pp.titleKey = collationKey(r.lang.Locale, pp.title)
	if pp.seoTitle, err = str(m, "seoTitle", r.file, false); err != nil {
		return nil, err
	}
	if pp.description, err = str(m, "description", r.file, true); err != nil {
		return nil, err
	}
	if pp.summary, err = str(m, "summary", r.file, false); err != nil {
		return nil, err
	}
	if pp.layout, err = str(m, "layout", r.file, false); err != nil {
		return nil, err
	}
	if pp.translationOf, err = str(m, "translationOf", r.file, false); err != nil {
		return nil, err
	}
	for _, k := range []string{"date", "lastmod"} {
		s, err := str(m, k, r.file, false)
		if err != nil {
			return nil, err
		}
		if s == "" {
			continue
		}
		t, err := parseDate(s)
		if err != nil {
			return nil, fmt.Errorf("%s: %s %q must be YYYY-MM-DD or RFC 3339", r.file, k, s)
		}
		if k == "date" {
			pp.date = t
		} else {
			pp.lastmod = t
		}
	}
	pp.ownLastmod = !pp.lastmod.IsZero()
	if pp.seoTitle != "" && pp.seoTitle == pp.title {
		return nil, fmt.Errorf("%s:%d: seoTitle repeats title; remove seoTitle (the title is used when it is missing)", r.file, keyLine(m, "seoTitle"))
	}
	if pp.kind == "page" && pp.ownLastmod && pp.lastmod.Equal(pp.date) {
		return nil, fmt.Errorf("%s:%d: lastmod equals date; remove lastmod (it defaults to date)", r.file, keyLine(m, "lastmod"))
	}
	pp.ownDate = !pp.date.IsZero()
	if pp.lastmod.IsZero() {
		pp.lastmod = pp.date
	}
	if v, ok := m.Peek("weight"); ok {
		w, ok := v.(int)
		if !ok || w <= 0 {
			return nil, fmt.Errorf("%s: weight must be a positive integer", r.file)
		}
		pp.weight = w
	}
	if v, ok := m.Peek("noindex"); ok {
		b, ok := v.(bool)
		if !ok || !b {
			return nil, fmt.Errorf("%s: noindex must be true when present", r.file)
		}
		pp.noIndex = true
	}
	return pp, nil
}

func mediaType(name string) string {
	t := mime.TypeByExtension(path.Ext(name))
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = t[:i]
	}
	return t
}

func parseDate(s string) (time.Time, error) {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, s)
}

func (p *Project) loadStatic() error {
	dir := filepath.Join(p.Root, "static")
	return filepath.WalkDir(dir, func(full string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return filepath.SkipDir
		}
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, _ := filepath.Rel(dir, full)
		rel = filepath.ToSlash(rel)
		switch rel {
		case "robots.txt", "sitemap.xml", "404.html":
			p.errs.add("static/%s: lyn generates this file; remove it from static/", rel)
		case "_headers", "_redirects", "og-image.png", "apple-touch-icon.png", "favicon.ico":
		default:
			p.checkFileName("static/"+rel, rel)
		}
		p.static = append(p.static, rel)
		if fi, err := d.Info(); err == nil {
			p.staticStamps = append(p.staticStamps, scanStamp(fi))
		} else {
			p.staticStamps = append(p.staticStamps, "")
		}
		return nil
	})
}

func (p *Project) buildMenus() error {
	for _, s := range p.Sites {
		menus := yamlite.NewMap()
		for i, name := range s.Menus.Keys {
			list, ok := s.Menus.Vals[i].([]any)
			if !ok {
				return fmt.Errorf("site.yml: menu %q must be a list", name)
			}
			byName := map[string]*MenuEntry{}
			var roots []*MenuEntry
			var all []*MenuEntry
			for _, item := range list {
				m, ok := item.(*yamlite.Map)
				if !ok {
					return fmt.Errorf("site.yml: menu %q entries must be mappings", name)
				}
				if err := expectKeys(m, "site.yml", "name", "pageRef", "url", "weight", "parent", "params", "title"); err != nil {
					return err
				}
				e := &MenuEntry{Params: yamlite.NewMap()}
				var err error
				if e.Name, err = str(m, "name", "site.yml", true); err != nil {
					return err
				}
				e.Title, _ = str(m, "title", "site.yml", false)
				e.parent, _ = str(m, "parent", "site.yml", false)
				if v, ok := m.Peek("weight"); ok {
					e.Weight, _ = v.(int)
				}
				if v, ok := m.Peek("params"); ok {
					if pm, ok := v.(*yamlite.Map); ok {
						e.Params = pm
						p.trackMap(pm, "menus."+name+"."+e.Name+".params")
					}
				}
				ref, _ := str(m, "pageRef", "site.yml", false)
				u, _ := str(m, "url", "site.yml", false)
				switch {
				case ref != "" && u != "":
					return fmt.Errorf("site.yml: menu entry %q has both pageRef and url", e.Name)
				case ref != "":
					key := "/" + strings.Trim(ref, "/") + "/"
					if key == "//" {
						key = "/"
					}
					pg := s.byPath[key]
					if pg == nil {
						p.errs.add("site.yml:%d: menu %q entry %q points to %s, which is not a %s page%s", m.Lines[m.Find("pageRef")], name, e.Name, ref, s.Language.Code, nearest(key, keysOf(s.byPath)))
						continue
					}
					e.Page, e.URL = pg, pg.RelPermalink
				case u != "":
					e.URL = u
				}
				if _, dup := byName[e.Name]; dup {
					return fmt.Errorf("site.yml: menu %q has two entries named %q", name, e.Name)
				}
				byName[e.Name] = e
				all = append(all, e)
			}
			for _, e := range all {
				if e.parent == "" {
					roots = append(roots, e)
					continue
				}
				parent, ok := byName[e.parent]
				if !ok {
					return fmt.Errorf("site.yml: menu entry %q has unknown parent %q", e.Name, e.parent)
				}
				parent.Children = append(parent.Children, e)
			}
			sortEntries := func(list []any) {
				slices.SortStableFunc(list, func(a, b any) int {
					return cmp.Compare(a.(*MenuEntry).Weight, b.(*MenuEntry).Weight)
				})
			}
			var out []any
			for _, e := range roots {
				out = append(out, e)
			}
			sortEntries(out)
			for _, e := range all {
				sortEntries(e.Children)
			}
			menus.Set(name, out, s.Menus.Lines[i])
		}
		p.trackMap(menus, "menus."+s.Language.Code)
		s.Menus = menus
	}
	return p.errs.err()
}

func walkParallel(list func(rel string) ([]fs.DirEntry, error), fn func(rel string, d fs.DirEntry) error) error {
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	queue := []string{""}
	active := 0
	var firstErr error
	var wg sync.WaitGroup
	for range walkWorkers {
		wg.Go(func() {
			for {
				mu.Lock()
				for len(queue) == 0 && active > 0 {
					cond.Wait()
				}
				if len(queue) == 0 {
					mu.Unlock()
					cond.Broadcast()
					return
				}
				rel := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				active++
				mu.Unlock()
				var subdirs []string
				entries, err := list(rel)
				for _, e := range entries {
					if err != nil {
						break
					}
					if strings.HasPrefix(e.Name(), ".") {
						continue
					}
					child := e.Name()
					if rel != "" {
						child = rel + "/" + child
					}
					if err = fn(child, e); err == nil && e.IsDir() {
						subdirs = append(subdirs, child)
					}
				}
				mu.Lock()
				firstErr = cmp.Or(firstErr, err)
				queue = append(queue, subdirs...)
				active--
				mu.Unlock()
				cond.Broadcast()
			}
		})
	}
	wg.Wait()
	return firstErr
}

const walkWorkers = 8

func keyLine(m *yamlite.Map, key string) int {
	for i, k := range m.Keys {
		if k == key {
			return m.Lines[i]
		}
	}
	return 0
}

var fileSegRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*(\.[a-z0-9]+)*$`)

var rasterExts = []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tif", ".tiff"}

func (p *Project) checkFileName(where, rel string) {
	for seg := range strings.SplitSeq(rel, "/") {
		if !fileSegRE.MatchString(seg) {
			p.errs.add("%s: file and folder names must be lowercase words joined by hyphens (%s)", where, suggestFileName(seg))
			return
		}
	}
	if ext := strings.ToLower(path.Ext(rel)); slices.Contains(rasterExts, ext) {
		p.errs.add("%s: raster images must be AVIF; convert it to %s.avif", where, strings.TrimSuffix(path.Base(rel), path.Ext(rel)))
	}
}

func suggestFileName(seg string) string {
	ext := strings.ToLower(path.Ext(seg))
	if !fileSegRE.MatchString(strings.TrimPrefix(ext, ".")) {
		ext = ""
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSuffix(seg, path.Ext(seg))) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	return "e.g. " + b.String() + ext
}

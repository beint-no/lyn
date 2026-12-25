package build

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var headerNameRE = regexp.MustCompile(`^!?\s*[A-Za-z0-9-]+$`)
var placeholderRE = regexp.MustCompile(`:[A-Za-z]\w*`)

func (p *Project) readHeaders() ([]byte, bool) {
	if !p.headersLoaded {
		p.headersLoaded = true
		if b, err := os.ReadFile(filepath.Join(p.Root, "static", "_headers")); err == nil {
			p.headersRaw = b
			p.headersOK = true
		}
	}
	return p.headersRaw, p.headersOK
}

func (p *Project) checkHeaders(files map[string]bool) {
	b, ok := p.readHeaders()
	if !ok {
		p.errs.add("static/_headers: missing; create it with the rule /* and the header X-Content-Type-Options: nosniff")
		return
	}
	nosniff := false
	hsts := false
	referrerPolicy := false
	frameOptions := false
	permissionsPolicy := false
	var urls []string
	allURLs := func() []string {
		if urls == nil {
			urls = make([]string, 0, len(files)*2)
			for f := range files {
				urls = append(urls, "/"+f)
				if f == "index.html" || strings.HasSuffix(f, "/index.html") {
					urls = append(urls, "/"+strings.TrimSuffix(f, "index.html"))
				}
			}
		}
		return urls
	}
	seen := map[string]int{}
	rule, ruleLine, headers := "", 0, 0
	closeRule := func() {
		if rule != "" && headers == 0 {
			p.errs.add("static/_headers:%d: rule %s sets no headers; add indented \"Name: value\" lines or remove it", ruleLine, rule)
		}
	}
	n := 0
	for line := range strings.SplitSeq(string(b), "\n") {
		n++
		trim := strings.TrimSpace(line)
		switch {
		case trim == "":
			continue
		case strings.HasPrefix(trim, "#"):
			p.errs.add("static/_headers:%d: comments are not allowed", n)
		case line[0] == ' ' || line[0] == '\t':
			if rule == "" {
				p.errs.add("static/_headers:%d: header line before any URL rule; start with a path such as /*", n)
				continue
			}
			headers++
			if strings.HasPrefix(trim, "!") {
				if !headerNameRE.MatchString(trim) {
					p.errs.add("static/_headers:%d: expected \"! Header-Name\" to detach a header", n)
				}
				continue
			}
			name, value, ok := strings.Cut(trim, ":")
			if !ok || !headerNameRE.MatchString(name) || strings.HasPrefix(name, "!") {
				p.errs.add("static/_headers:%d: expected an indented \"Header-Name: value\" line", n)
			} else if strings.TrimSpace(value) == "" {
				p.errs.add("static/_headers:%d: header %s has no value", n, name)
			} else if rule == "/*" {
				val := strings.TrimSpace(value)
				switch {
				case strings.EqualFold(name, "X-Content-Type-Options") && val == "nosniff":
					nosniff = true
				case strings.EqualFold(name, "Strict-Transport-Security") && strings.HasPrefix(val, "max-age="):
					hsts = true
				case strings.EqualFold(name, "Referrer-Policy"):
					referrerPolicy = true
				case strings.EqualFold(name, "X-Frame-Options") && (val == "DENY" || val == "SAMEORIGIN"):
					frameOptions = true
				case strings.EqualFold(name, "Permissions-Policy"):
					permissionsPolicy = true
				}
			}
		default:
			closeRule()
			rule, ruleLine, headers = trim, n, 0
			if prev, ok := seen[trim]; ok {
				p.errs.add("static/_headers:%d: rule %s is already defined on line %d; merge them", n, trim, prev)
			}
			seen[trim] = n
			pattern := trim
			if rest, ok := strings.CutPrefix(trim, p.BaseURL); ok && strings.HasPrefix(rest, "/") {
				pattern = rest
			} else if strings.HasPrefix(trim, "https://") {
				continue
			} else if !strings.HasPrefix(trim, "/") {
				p.errs.add("static/_headers:%d: URL rule %q must start with / or https://", n, trim)
				continue
			}
			if strings.HasPrefix(pattern, "/"+assetDir) {
				p.errs.add("static/_headers:%d: lyn already caches /%s* immutably; remove this rule", n, assetDir)
				continue
			}
			if pattern == "/*" {
				if len(files) == 0 {
					p.errs.add("static/_headers:%d: rule %s matches no file in the build; fix the path or remove the rule", n, trim)
				}
				continue
			}
			re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$"
			re = placeholderRE.ReplaceAllString(re, "[^/]+")
			rx, err := regexp.Compile(re)
			if err != nil {
				p.errs.add("static/_headers:%d: invalid URL rule %s", n, trim)
				continue
			}
			matched := slices.ContainsFunc(allURLs(), rx.MatchString)
			if !matched {
				p.errs.add("static/_headers:%d: rule %s matches no file in the build; fix the path or remove the rule", n, trim)
			}
		}
	}
	closeRule()
	if !hsts {
		p.errs.add("static/_headers: the rule /* must set Strict-Transport-Security: max-age=31536000")
	}
	if !nosniff {
		p.errs.add("static/_headers: the rule /* must set X-Content-Type-Options: nosniff so browsers never guess a file's type")
	}
	if !referrerPolicy {
		p.errs.add("static/_headers: the rule /* must set Referrer-Policy (e.g. strict-origin-when-cross-origin)")
	}
	if !frameOptions {
		p.errs.add("static/_headers: the rule /* must set X-Frame-Options to DENY or SAMEORIGIN")
	}
	if !permissionsPolicy {
		p.errs.add("static/_headers: the rule /* must set Permissions-Policy (e.g. camera=(), microphone=(), geolocation=())")
	}
}

const assetDir = "_assets/"

const assetHeaders = "/_assets/*\n  Cache-Control: public, max-age=31536000, immutable\n"

func (p *Project) headers() []byte {
	b, _ := p.readHeaders()
	b = bytes.TrimRight(b, "\n")
	out := make([]byte, 0, len(b)+2+len(assetHeaders))
	out = append(out, b...)
	if len(out) > 0 {
		out = append(out, "\n\n"...)
	}
	return append(out, assetHeaders...)
}

# lyn

Fast, agent-friendly static site generator. Builds into `public/` and **fails on anything broken or unused**: broken links/fragments, missing images, dead CSS, unstyled classes, unused translations/params/front matter/partials/layouts/assets/files, unsafe template output, invalid HTML, and more. One way per task; `site.yml` is the only config file.

```
lyn build [dir]     build into public/ (incremental when .lyn/state exists)
lyn serve [dir]     build, serve on http://localhost:1313, rebuild on change
lyn inspect [dir]   print config (baseURL, title, endpoints, params, languages) and all pages as JSON
lyn links [dir]     build, then check all external links over the network
lyn version         print version
```

`lyn links` fetches each distinct external URL once (4 concurrent/host), fails on 404/410/NXDOMAIN, and lists unverified URLs (bot blocks, errors, timeouts) without failing. Sibling lyn sites in the repo are skipped (checked at build time). Connection hints (`preconnect`, `dns-prefetch`) require allowed `externalHosts` and do not keep files alive.

Install: `go install github.com/beint-no/lyn/cmd/lyn@latest` (or download macOS/Linux binaries + checksums from [releases](https://github.com/beint-no/lyn/releases); CI should use releases).

## Site layout

```
site.yml                    only configuration file
content/<lang>/_index.md    home page; every folder with pages requires _index.md
content/<lang>/a/_index.md  section /a/
content/<lang>/a/b/index.md page /a/b/ plus bundle files (b/*.svg, ...)
layouts/base.html           base document with {{ block "name" . }} slots
layouts/<layout>.html       home, section, page, 404, or front matter layout
layouts/partials/*.html     partials ({{ partial "name" ctx }})
layouts/shortcodes/*.html   shortcodes ({{< name key="value" >}})
i18n/<lang>.yml             translations (snake_case keys, all languages)
data/**/*.json              strict JSON, no null (site.Data.<folder>.<file>)
assets/**                   fingerprinted under /_assets/ ({{ asset "site.css" }}); CSS/JS minified
static/                     copied verbatim
static/favicon.svg          required; renders /apple-touch-icon.png, /favicon.ico, /og-image.png
```

Never edit generated `public/` or `.lyn/`.

## Configuration and data

`site.yml`, front matter, and `i18n/` use one strict YAML subset (data files are JSON): block maps/lists, double-quoted or plain strings, `|`/`>` blocks, and one-line `[a, b]` lists. `#` lines are only valid inside block scalars. Only `true`, `false`, canonical integers, and decimals are typed (`NO` and `0150` stay strings). No comments, `null`, anchors, tags, single quotes, or duplicate keys. Errors report file and line.

```yaml
baseURL: https://example.no/
title: Example
endpoints: ["/submit"]
externalHosts: [www.youtube-nocookie.com]
languages:
  - code: nb
    locale: nb-NO
    label: Norsk
    menus:
      main:
        - name: Guides
          pageRef: /guider
          weight: 1
params:
  contact:
    email: post@example.no
```

- **Languages**: first language serves at `/`, others at `/<code>/`. Matching paths group into `.AllTranslations`; different translated paths declare `translationOf: /path/` (first language's path, must exist and be claimed once). Sitemap alternates come from rendered `<link rel="alternate" hreflang="…">` tags (including `x-default`, absolute HTTPS `.Permalink`, actual variants only; identical paths add no alternates; local noindex targets excluded). Use `i18n/` only on multi-language sites (single-language sites write text in templates or `params`).
- **Links & hosts**: `endpoints` declares Worker paths (e.g. form handlers). Links to sibling lyn sites in the same repo (any folder with `site.yml` under `.git`, matched by `baseURL`) are verified automatically against their pages, bundles, static/generated files, endpoints, and redirects (`www.` links to them fail). `externalHosts` lists every other host loaded from or posted to (scripts, stylesheets, images, frames, media, preloads, forms, CSS `url()`/`@import`); unlisted or unused hosts fail (plain `<a href>` needs no entry).
- **Front matter**: `title` and `description` (required), `seoTitle`, `summary`, `layout`, `date`, `lastmod` (`YYYY-MM-DD` or RFC 3339), `weight`, `noindex: true`. Custom keys must be typed (`string`, `bool`, `int`, `list`, `map`) in `site.yml` under `pageParams` (template-readable via `.Params.key`) or `toolParams` (`lyn inspect` only). Unknown keys, wrong types, unread values, and unused declarations fail.
- **Paths & images**: folder/file names (`content/`, `static/`, `assets/`) must be lowercase hyphenated words; folder path = URL. Raster images must be AVIF.

## Templates

Go template syntax compiled once to closures with compile-time contextual HTML escaping and static name checking. Template comments are disallowed.

- **Contextual escaping**: text, quoted attr, URL attr (unsafe schemes fail), `style` attr (CSS-safe only), inside tag (`attr` only), `<script>` (`json` only). Unquoted attrs, inline event handlers, and output inside HTML comments fail to compile.
- **Compile-time minification**: HTML comments and inter-block whitespace are stripped at compile time (no runtime HTML minifier).
- **Partials**: pure and auto-memoized per arg value (adaptively disabled when calls never repeat; no `partialCached`). Output markup or end with `{{ return value }}`.
- **Lookups**: uppercase = struct field (`.Title`, checked at compile time); lowercase = map key (`.Params.badge`, printing missing values fails at render time).

Fields & methods:
- **Page**: `Title SeoTitle Description Summary Content TableOfContents WordCount ReadingTime RawContent RelPermalink Permalink Kind IsHome IsSection IsPage Parent Ancestors Pages RegularPages RegularPagesRecursive Sections Resources Params Language Translations AllTranslations IsTranslated Date Lastmod Weight Layout Section CurrentSection Path Name File Site NoIndex`; methods `GetPage Param HasFragment IsAncestor IsDescendant`.
- **Site**: `Title BaseURL Params Menus Home Pages RegularPages Sections Language Languages Data GetPage`.
- **Menu entry**: `Name Title URL Page Weight Params Children HasChildren`.
- **Resource**: `Name RelPermalink Permalink Integrity MediaType Content Width Height` (SVG/PNG/JPEG/GIF/WebP/AVIF); lists: `Get Match`. `asset` accepts literals (compile-time checked) or expressions (render-time checked).
- **Language**: `Code Locale Label Title Weight Home`. **Time**: `Format Year IsZero`. **Shortcode**: `Get Inner Page Params`.

Functions: `partial site page T asset link absURL year fail` · logic `and or not eq ne lt le gt ge default cond` · collections `dict list append merge index first last after in where sort uniq reverse seq len` · strings `print printf lower upper trim trimSpace trimPrefix trimSuffix hasPrefix hasSuffix contains replace replaceRE findRE findRESubmatch htmlUnescape split join truncate plainify markdownify slug urlquery` · numbers `int float string add sub mul div mod round floor ceil` · output `safeHTML attr json`.

`T` takes compile-time-checked literal keys; `.Summary` is inline Markdown; `truncate` cuts at word boundaries + `" …"`; `WordCount` counts rendered content; `link "/path"` returns canonical URL or fails.

## Markdown

Goldmark with GFM, definition lists, footnotes, typographer, `{.class}` attrs, and raw HTML. Links resolve to canonical URLs (`http://`, own-domain, and broken links fail). Images resolve from page bundle or `static/`, get `width`/`height`, and lazy-load after the first. Tables wrap in `<div class="table-scroll">`; code blocks get `tabindex="0"`. Headings get GitHub-style IDs (lowercase, letters/digits/`-`/`_`, spaces → `-`) or explicit `{#id}`. Shortcode inner content is Markdown.

## Build checks (all fail the build)

- **Content & config**: invalid YAML, unknown keys, missing `title`/`description`, non-ASCII or `_index.md`-less folders, standalone `.md` files, invalid UTF-8, unrendered page body, redundant values (`seoTitle == title`, `lastmod == date`), `i18n/` on single-language sites, future `date`/`lastmod`, `lastmod < date`.
- **Links & redirects**: indexable pages unreachable from language homepages via indexable navigation (disconnected sections, translation-only loops; `noindex` exempt); broken internal links/fragments (Markdown, templates, meta, CSS `url()`); missing trailing slashes; links hitting `_redirects`; redirects with existing source, missing target, chains, or loops; `http://`, protocol-relative, `href="#"`, mistyped schemes (`htps://`, `https//`, bare `www.`), external URLs with spaces/credentials/invalid hosts; non-`+<cc><digits>` `tel:`; invalid/unencoded/`+`-spaced `mailto:` (`urlquery` uses `%20`); `_redirects` limits (2,000 static, 100 dynamic—all rules from first splat/placeholder onward count as dynamic, max 1,000 chars/line, source `/` path, target `/` or `https://`, explicit status in `200/301/302/303/307/308`); missing/mismatched canonical or `og:url`, canonical on 404, invalid/incomplete same-domain `hreflang`.
- **HTML & metadata**: unbalanced tags, self-closed non-void tags (`<div/>`), duplicate IDs, IDs with spaces, missing/duplicate `<title>` (10–90 chars on indexable) or meta description (50–200 chars on indexable), indexable pages without exactly one `<h1>`, `noindex` without robots meta, missing `alt`, unlabeled `<a>`/`<button>` (empty script targets allowed with `id`/`data-*`/`hidden`), empty headings, `<iframe>` without `title`, dangling `<label for>`, invalid/incomplete JSON-LD (must have `"@context": "https://schema.org"` and no empty/whitespace-only values), inline `<style>`, visible Markdown/shortcode syntax.
- **HTML structure**: missing `<!doctype html>`, `<meta charset>`, `<meta name="viewport">`, `<html lang>` (must match page code/locale), or single non-hidden `<main>`; unlabeled `<input>`/`<select>`/`<textarea>`; missing `og:title`/`og:description`/`og:image`/`og:url`/`og:type`/`twitter:card` on indexable pages; relative `og:image`/`og:url`; HTML > 500 KB; zoom-blocking viewport (`user-scalable=no`, `maximum-scale < 5`); blocking `<script src>` (needs `defer`, `async`, or `type="module"`); browser-rearranged nesting (blocks in `<p>`/phrasing, interactive elements in `<a>`/`<button>`, nested `<form>`, misplaced `<li>`/`<dt>`/`<dd>`/table parts/`<option>`/`<summary>`/`<legend>`/`<figcaption>`/`<source>`/`<track>`, direct text/elements in lists/tables/rows, head-only tags outside `<head>`); unknown elements (custom elements need `-`) or unknown/duplicate attrs outside `<svg>`/`<math>`; invalid enumerated attr values (`type`, `method`, `enctype`, `rel`, `target`, `loading`, `decoding`, `fetchpriority`, `autocomplete`, `inputmode`, `enterkeyhint`, `crossorigin`, `referrerpolicy`, `popover`, `dir`, `translate`, `spellcheck`, `hidden`, etc.); boolean attrs with values (`required="false"`); invalid `lang`/`hreflang`; positive `tabindex`; `width`/`height` with units; broken `popovertarget`/`commandfor`/`list`/`form`/`aria-*` ID refs; `<img>` missing `width`/`height` or wrong aspect ratio (±1 px); invalid `srcset`/`sizes`; duplicate `<meta>` names; skipped heading levels in `<main>`; inline JS syntax errors.
- **Text**: mojibake (`Ã¸`, `â€™`, `�`) outside code, placeholders (`lorem ipsum`, `TODO`, `FIXME`, `TBD`, `[insert`), literal entities (`&nbsp;`), unrendered Markdown (`[^1]`, `[text][ref]`, `## `, table rows) in text/`alt`/`title`/`aria-label`/descriptions.
- **Files, budgets & i18n**: SVGs (`static/`, bundles, `assets/`) must be well-formed XML with `<svg viewBox>`, `xmlns` + declared prefixes in `static/`, and no `<script>`/event handlers/external refs; `static/` JS must parse; CSS must use valid properties/descriptors/at-rules/pseudo-classes/keywords with no duplicate property+value in a rule; size caps: AVIF/SVG ≤ 500 KB, CSS/JS ≤ 150 KB (post-minify for `assets/`); `static/_headers` required (`/*` must set `Strict-Transport-Security`, `X-Content-Type-Options: nosniff`, `Referrer-Policy`, `X-Frame-Options` `DENY`|`SAMEORIGIN`, `Permissions-Policy`; path + indented `Name: value` lines; every rule must match ≥1 built file; no `/_assets/` rule); ≤ 50,000 indexable pages; matching translation format verbs across languages and matching `T` argument types.
- **Dead code**: unused CSS classes, unstyled classes, CSS `#id` / JS `getElementById`/`querySelector("#id")` targeting missing IDs, unused CSS custom properties, `var()` without fallback for undefined properties, unread `data-*` attrs, unused translations/params/data keys/front matter params/menus/layouts/partials/shortcodes/assets/bundle files/linked `static/` files. Assets must reach rendered HTML, metadata, JSON-LD, or linked CSS (or embedded `.Content` for SVG); static downloads must be linked (`indexnow.txt`, `ads.txt`, etc. exempt). Same checks run on incremental rebuilds.

## Error messages

Sorted by `file:line: what is wrong; what to do`, plus the source line and affected pages for templates:

```
layouts/partials/card.html:4: broken link /guider/lon/: no page, file or endpoint at /guider/lon/ (did you mean /guider/lonn/?)
      | <a class="more" href="/guider/lon/">x</a>
      on 2 pages: /, /guider/
```

HTML errors map back to template lines (re-rendered with source tracking only on failure, so passing builds pay nothing), front matter lines, or Markdown lines. Repeated template errors report once with page count and examples; failed lookups suggest the nearest valid name.

## Headers & Cloudflare Worker (`sky.toml`)

`public/_headers` = `static/_headers` + immutable 1-year caching for `/_assets/*`.

If [`sky.toml`](https://github.com/beint-no/sky) is present, lyn verifies `workers_dev = false`, `preview_urls = false`, `assets.directory = "./public"`, `assets.not_found_handling = "404-page"`, and `baseURL` host in `domains`/`routes` (other Worker config files fail). `endpoints` require `main`, and unless `assets.run_worker_first = true` it must cover every endpoint and every `/api/` path matched in Worker `pathname` checks (`*` spans segments; `!` exclusions always win).

## Generated images

Icons and `/og-image.png` are rendered by lyn and cached under `<OS cache>/lyn/` keyed by exact inputs and binary so unchanged clean builds skip rendering.

- **Icons**: generated from `static/favicon.svg` → `/apple-touch-icon.png` (180×180 opaque, background from first shape's stroke/fill) and `/favicon.ico` (32×32). Supported SVG subset: square `viewBox`, `rect`, `circle`, `path` (all commands), `g`, `linearGradient`, solid `#rgb`/`#rrggbb`, stroke width/caps/joins, `matrix()` (no `<text>`—convert to paths).
- **Social share image**: uses `static/og-image.png` verbatim if present (must be 1200×630 PNG and referenced). Otherwise generates 1200×630 `/og-image.png`: `baseURL` host in accent (darkened to ≥4.5:1 on white), bold brand (`title` up to first ` | `/` – `/` — `/` - `, shrunk only if wider than one line), semibold home `summary` (fallback: `description`, max 5 lines, ellipsized), shadowed `static/favicon.svg` on right, bottom accent bar, white-tinted accent background. Uses embedded Inter (SIL OFL) with kerning; characters outside Inter's Latin subset fail. Accent = favicon's most saturated colour legible on white. Link via `{{ absURL "/og-image.png" }}`.

## Incremental builds

Each page records all inputs read (other pages, listings, lookups, translations, map keys, data, assets, image sizes, templates, memoized partials). Rebuilds hash inputs, re-render only affected pages, rewrite only changed files, and re-run site-wide checks on stored records—producing identical output and errors to a cold build. Unchanged files/folders (size, mtime, inode) aren't re-read; minified CSS/JS live in `.lyn/content`; cache files append deltas and compact when needed. Output write failures trigger a full rebuild next run. `lyn serve` reuses its content scan and reads only watcher-reported paths (rescanning after load errors). Randomized equivalence tests verify byte-identical incremental vs cold builds across hundreds of edits.

## Development & benchmarks

Run `gofmt -l .`, `go vet ./...`, and `go test ./...` before committing (`TestIncrementalWork` enforces exact render/reuse/write counts for both `build` and `serve`).

Manual benchmarks (100 / 1,000 / 5,000-article fixtures; `Build` reloads state, `Serve` reuses builder; timings exclude setup/editing/startup/polling):

```sh
go test ./bench -run '^$' -bench . -benchmem -count=10 > /tmp/lyn-before.txt
# repeat on candidate -> /tmp/lyn-after.txt
go run golang.org/x/perf/cmd/benchstat@latest /tmp/lyn-before.txt /tmp/lyn-after.txt
```

Filter a single workload with e.g. `-bench '^BenchmarkBuild$/^1000$/^ServeBody$'`.

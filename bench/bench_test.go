package bench

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beint-no/lyn/bench/gen"
	"github.com/beint-no/lyn/build"
)

func runBuild(t testing.TB, builder *build.Builder) *build.Result {
	t.Helper()
	r, err := builder.Build()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type edit struct {
	name, file, from, to string
}

func edits(n int) []edit {
	p := gen.Plan(n).Pages[n/2]
	file := filepath.Join("content/nb", p.Section, p.Slug, "index.md")
	return []edit{
		{"Body", file, "## Detaljer", "## Nye detaljer"},
		{"Title", file, "title: ", "title: Ny "},
		{"Partial", "layouts/partials/card.html", "<p>{{ .Summary }}", "<p>Kort: {{ .Summary }}"},
	}
}

func (e edit) prepare(t testing.TB, dir string) func() {
	t.Helper()
	file := filepath.Join(dir, e.file)
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(original, []byte(e.from), []byte(e.to), 1)
	if bytes.Equal(original, changed) {
		t.Fatalf("%s edit did not change %s", e.name, file)
	}
	write := func(data []byte) {
		if err := os.WriteFile(file, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { write(original) })
	next, prev := changed, original
	return func() {
		write(next)
		next, prev = prev, next
	}
}

func TestIncrementalWork(t *testing.T) {
	for _, mode := range []string{"Build", "Serve"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			const articlesPerSection = 50
			gen.GenerateLyn(dir, 2*articlesPerSection)
			builder := build.NewBuilder(dir)
			cold := runBuild(t, builder)
			check := func(name string, maxRendered, written int) {
				t.Helper()
				if mode == "Build" {
					builder = build.NewBuilder(dir)
				}
				r := runBuild(t, builder)
				if r.Full || r.Pages != cold.Pages || r.Reused+r.Rendered != cold.Pages {
					t.Fatalf("%s: expected an incremental build of %d pages, got %s", name, cold.Pages, r)
				}
				if r.Rendered > maxRendered || r.Written != written || r.Copied != 0 || r.Removed != 0 {
					t.Errorf("%s: want at most %d pages rendered, %d written and no copies or removals, got %s", name, maxRendered, written, r)
				}
			}
			check("unchanged", 0, 0)
			for _, e := range edits(2 * articlesPerSection) {
				toggle := e.prepare(t, dir)
				toggle()
				if mode == "Serve" {
					builder.Changed(filepath.Join(dir, e.file), false)
				}
				switch e.name {
				case "Body":
					check(e.name, 2, 1)
				case "Title":
					check(e.name, articlesPerSection+2, 2)
				case "Partial":
					check(e.name, cold.Pages-1, cold.Pages-1)
				default:
					t.Fatalf("missing work limits for %s", e.name)
				}
			}
		})
	}
}

func benchmarkEdit(b *testing.B, dir string, e edit, mode string) {
	toggle := e.prepare(b, dir)
	file := filepath.Join(dir, e.file)
	builder := build.NewBuilder(dir)
	runBuild(b, builder)
	var rendered, written int
	for b.Loop() {
		b.StopTimer()
		toggle()
		b.StartTimer()
		if mode == "Serve" {
			builder.Changed(file, false)
		} else {
			builder = build.NewBuilder(dir)
		}
		r := runBuild(b, builder)
		rendered += r.Rendered
		written += r.Written
	}
	b.ReportMetric(float64(rendered)/float64(b.N), "rendered/op")
	b.ReportMetric(float64(written)/float64(b.N), "written/op")
}

func BenchmarkBuild(b *testing.B) {
	for _, n := range []int{100, 1000, 5000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			dir := b.TempDir()
			gen.GenerateLyn(dir, n)
			past := time.Unix(0, 0)
			if err := filepath.WalkDir(filepath.Join(dir, "content"), func(path string, _ os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				return os.Chtimes(path, past, past)
			}); err != nil {
				b.Fatal(err)
			}
			b.Run("Load", func(b *testing.B) {
				for b.Loop() {
					if _, err := build.Load(dir); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("Cold", func(b *testing.B) {
				for b.Loop() {
					b.StopTimer()
					for _, name := range []string{"public", ".lyn"} {
						if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
							b.Fatal(err)
						}
					}
					b.StartTimer()
					runBuild(b, build.NewBuilder(dir))
				}
			})
			b.Run("NoChange", func(b *testing.B) {
				runBuild(b, build.NewBuilder(dir))
				for b.Loop() {
					runBuild(b, build.NewBuilder(dir))
				}
			})
			for _, e := range edits(n) {
				for _, mode := range []string{"Build", "Serve"} {
					b.Run(mode+e.name, func(b *testing.B) {
						benchmarkEdit(b, dir, e, mode)
					})
				}
			}
		})
	}
}

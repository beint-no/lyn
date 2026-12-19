package build

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOGImage(t *testing.T) {
	d := site(t)
	b := NewBuilder(d)
	if _, err := b.Build(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(d, "public", ogName)
	read := func() []byte {
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	first := read()
	img, err := png.Decode(bytes.NewReader(first))
	if err != nil || img.Bounds().Dx() != ogW || img.Bounds().Dy() != ogH {
		t.Fatalf("og-image: %v %v", err, img.Bounds())
	}
	if c := color.NRGBAModel.Convert(img.At(ogW/2, ogH-1)).(color.NRGBA); c != (color.NRGBA{0x17, 0x68, 0xef, 255}) {
		t.Fatalf("accent bar %v, want the favicon colour", c)
	}
	if c := color.NRGBAModel.Convert(img.At(4, 4)).(color.NRGBA); c.B <= c.R || c.R < 235 {
		t.Fatalf("background %v is not a light accent tint", c)
	}
	past := time.Now().Add(-time.Hour)
	os.Chtimes(out, past, past)
	if _, err := NewBuilder(d).Build(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(out); !fi.ModTime().Equal(past) {
		t.Fatal("an unchanged og-image was rendered again")
	}
	edit(t, d, "content/nb/_index.md", "description:", "summary: Ny *oppsummering*\ndescription:")
	if _, err := NewBuilder(d).Build(); err != nil {
		t.Fatal(err)
	}
	second := read()
	if bytes.Equal(first, second) {
		t.Fatal("changing the home summary kept the old og-image")
	}
	edit(t, d, "site.yml", "title: Eksempel", "title: Nytt navn")
	if _, err := NewBuilder(d).Build(); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(second, read()) {
		t.Fatal("changing the site title kept the old og-image")
	}
	generated := read()
	custom := testOGPNG(t, ogW, ogH, 100)
	write(t, d, filepath.Join("static", ogName), custom)
	if _, err := NewBuilder(d).Build(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal([]byte(custom), read()) {
		t.Fatal("the custom og-image was not copied as supplied")
	}
	if err := os.Remove(filepath.Join(d, "static", ogName)); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBuilder(d).Build(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(generated, read()) {
		t.Fatal("removing the custom og-image did not restore the generated one")
	}
}

func testOGPNG(t testing.TB, width, height int, shade uint8) string {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, width, height))
	img.SetGray(0, 0, color.Gray{Y: shade})
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.String()
}

func TestOGText(t *testing.T) {
	for in, want := range map[string]string{
		"Beint | Kunnskap, språk og deltakelse": "Beint",
		"Vese – søknadshjelp - og mer":          "Vese",
		"Hene styreportal":                      "Hene styreportal",
		"Teori-prøve — enkelt":                  "Teori-prøve",
	} {
		if got := brand(in); got != want {
			t.Fatalf("brand(%q) = %q, want %q", in, got, want)
		}
	}
	if got := inlinePlain("Regnskap **gjort** [enkelt](/om/ \"Om\") -- `nå`"); got != "Regnskap gjort enkelt – nå" {
		t.Fatalf("plain summary %q", got)
	}
	icon, err := parseIcon([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><defs><linearGradient id="g"><stop stop-color="#fde047"/><stop offset="1" stop-color="#f9a8d4"/></linearGradient></defs><rect width="64" height="64" rx="14" fill="url(#g)"/><path d="M20 20h24v24H20z" fill="none" stroke="#5b3fe0" stroke-width="4"/><circle cx="32" cy="32" r="4" fill="#fff"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	if a := icon.accent(); a != (color.NRGBA{0x5b, 0x3f, 0xe0, 255}) {
		t.Fatalf("accent %v, want the saturated stroke over the pale gradient", a)
	}
	long := ogText{host: "example.no", title: "Et svært langt nettstedsnavn som ikke får plass på én linje i bildet", tagline: string(bytes.Repeat([]byte("Regnskap for små bedrifter og foreninger. "), 20))}
	gen, err := prepareOGImage(long, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" fill="#fff"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(gen())); err != nil {
		t.Fatal(err)
	}
	semi, bold := faces()[0], faces()[1]
	lines := wrapLines(long.tagline, ogTagLines, func(s string) bool { return semi.measure(s, ogTagPx) <= ogCol })
	if len(lines) != ogTagLines || lines[len(lines)-1][len(lines[len(lines)-1])-3:] != "…" {
		t.Fatalf("tagline not capped: %q", lines)
	}
	if w := bold.measure("AV", 100); w >= bold.measure("A", 100)+bold.measure("V", 100) {
		t.Fatalf("no kerning: %v", w)
	}
}

package ansisvg

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestRenderColoursAndPositions(t *testing.T) {
	in := "\x1b[1;38;2;255;0;0mERR\x1b[0m ok\n\x1b[42m  \x1b[49m x"
	got := Render(in, Options{Title: "t", Cols: 10})

	for _, want := range []string{
		`width="116" height="68"`, // 2*16 + 10*8.4, 2*16 + 2*18
		`<text x="16" y="30" textLength="25.2" lengthAdjust="spacingAndGlyphs" fill="#ff0000" font-weight="bold">ERR</text>`,
		`<text x="49.6" y="30" textLength="16.8" lengthAdjust="spacingAndGlyphs" fill="#c0caf5">ok</text>`,
		`<rect x="16" y="34" width="16.8" height="18" fill="#9ece6a"/>`,
		`<text x="41.2" y="48"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %s\n%s", want, got)
		}
	}
}

func TestRenderIsWellFormedAndEscaped(t *testing.T) {
	got := Render("a<b & \"c\" 'd'\x1b[K\x1b7", Options{Title: "x < y"})
	dec := xml.NewDecoder(strings.NewReader(got))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("not well-formed XML: %v\n%s", err, got)
		}
	}
	if !strings.Contains(got, "a&lt;b &amp; &quot;c&quot; &apos;d&apos;") {
		t.Errorf("text not escaped:\n%s", got)
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("escape codes left in output")
	}
}

func TestWideRunesTakeTwoCells(t *testing.T) {
	runs, width := parseLine("📊 x", 0)
	if width != 4 {
		t.Fatalf("width = %d, want 4", width)
	}
	if len(runs) != 1 || runs[0].cells != 4 {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestLinesAreCutAtCols(t *testing.T) {
	_, width := parseLine("abcdef", 4)
	if width != 4 {
		t.Fatalf("width = %d, want 4", width)
	}
}

func TestPalette(t *testing.T) {
	cases := map[string]string{
		"31":           "#f7768e",
		"91":           "#ff899d",
		"38;5;196":     "#ff0000",
		"38;5;244":     "#808080",
		"38;5;4":       "#7aa2f7",
		"38;2;1;2;3":   "#010203",
		"38;2;999;0;0": "",
	}
	for params, want := range cases {
		var st style
		applySGR(params, &st)
		if st.fg != want {
			t.Errorf("%s: fg = %q, want %q", params, st.fg, want)
		}
	}
	var st style
	applySGR("7", &st)
	if fg, bg := colours(st); fg != defaultBG || bg != defaultFG {
		t.Errorf("reverse: %s on %s", fg, bg)
	}
}

func TestDeterministic(t *testing.T) {
	in := "\x1b[38;5;33mhello\x1b[0m world"
	first, second := Render(in, Options{}), Render(in, Options{})
	if first != second {
		t.Fatal("two renders differ")
	}
}

func TestBoxAndBlockCharactersAreShapes(t *testing.T) {
	got := Render("╭──╮\n│█░│\n╰──╯", Options{})
	for _, want := range []string{
		`<path d="M24.4 25A4.2 4.2 0 0 0 20.2 29.2V34" stroke="#c0caf5" stroke-width="1.2" fill="none"/>`,
		`<path d="M24.4 25H41.2" stroke="#c0caf5"`, // two dashes, one line
		`<rect x="24.4" y="36" width="8.4" height="14" fill="#c0caf5"/>`,
		`<rect x="32.8" y="36" width="8.4" height="14" fill="#c0caf5" opacity="0.25"/>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %s\n%s", want, got)
		}
	}
	if strings.Contains(got, "<text") {
		t.Errorf("box characters drawn as text:\n%s", got)
	}
}

func TestSquareCornersAndShadesAreShapes(t *testing.T) {
	got := Render("┌┐\n└┘\n▓▒", Options{})
	for _, want := range []string{
		`d="M24.4 25H20.2V34"`, `d="M24.4 25H28.6V34"`, `d="M20.2 34V43H24.4"`, `d="M28.6 34V43H24.4"`,
		`opacity="0.75"`, `opacity="0.5"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %s\n%s", want, got)
		}
	}
}

func TestTextAttributes(t *testing.T) {
	got := Render("\x1b[1;2;3;4mall\x1b[22;23;24mnone\x1b[7mback\x1b[27;39;49mfront", Options{})
	for _, want := range []string{
		` font-weight="bold" opacity="0.6" font-style="italic" text-decoration="underline">all<`,
		`fill="#c0caf5">none<`, `fill="#1a1b26">back<`, `fill="#c0caf5">front<`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %s\n%s", want, got)
		}
	}
}

func TestBackgroundsAndBrokenColours(t *testing.T) {
	for params, want := range map[string]string{
		"41": "#f7768e", "101": "#ff899d", "48;5;196": "#ff0000", "41;": "#f7768e", "41;x": "#f7768e",
		"48": "", "48;5": "", "48;5;300": "", "48;2;1": "", "48;9": "",
	} {
		var st style
		applySGR(params, &st)
		if st.bg != want {
			t.Errorf("%s: bg = %q, want %q", params, st.bg, want)
		}
	}
	st := style{bold: true, fg: "#010203"}
	applySGR("", &st)
	if st != (style{}) {
		t.Errorf("an empty sequence left %+v", st)
	}
}

func TestRowsControlAndCombiningCharacters(t *testing.T) {
	got := Render("a\x07e\u0301>\nsecond", Options{Rows: 1})
	if !strings.Contains(got, ">ae\u0301&gt;<") || strings.Contains(got, "second") {
		t.Errorf("output:\n%s", got)
	}
}

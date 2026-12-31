// Package ansisvg turns terminal output with ANSI colour codes into a
// standalone SVG picture. It draws the README capture of the CLI from the
// same View() the terminal shows, so the picture needs no screen recorder,
// no web fonts and no requests when it is viewed.
//
// Only SGR codes (ESC [ … m) are drawn: bold, faint, italic, underline,
// reverse, the 16 basic colours, the 256-colour palette and 24-bit colour.
// Other escape sequences are skipped.
package ansisvg

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"
)

// Options sets the picture's text and size.
type Options struct {
	// Title is the picture's accessible name, shown as its <title>.
	Title string
	// Cols is the terminal width in cells. Lines are cut at it. Zero means
	// the widest line.
	Cols int
	// Rows is the number of lines drawn. Zero means every line.
	Rows int
}

// Picture geometry, in pixels. A cell is 0.6 em wide, the advance of a
// typical monospace font; every run of text is stretched to its cells, so
// columns line up whatever font the viewer has.
const (
	cellWidth  = 8.4
	lineHeight = 18.0
	padding    = 16.0
	baseline   = 14.0 // from the top of a line
)

// Terminal colours. The picture has its own dark background, so it reads
// the same on light and dark pages.
const (
	defaultFG = "#c0caf5"
	defaultBG = "#1a1b26"
)

// basic holds the 16 ANSI colours (0–7 normal, 8–15 bright).
var basic = [16]string{
	"#15161e", "#f7768e", "#9ece6a", "#e0af68", "#7aa2f7", "#bb9af7", "#7dcfff", "#a9b1d6",
	"#414868", "#ff899d", "#9fe044", "#faba4a", "#8db0ff", "#c7a9ff", "#a4daff", "#c0caf5",
}

type style struct {
	fg, bg                                  string // "" is the default colour
	bold, faint, italic, underline, reverse bool
}

// run is text of one style on one line.
type run struct {
	col, cells int
	text       strings.Builder
	st         style
}

// Render draws ansi as an SVG document.
func Render(ansi string, opt Options) string {
	lines := strings.Split(strings.TrimRight(ansi, "\n"), "\n")
	if opt.Rows > 0 && len(lines) > opt.Rows {
		lines = lines[:opt.Rows]
	}
	parsed := make([][]*run, len(lines))
	widest := 0
	for i, l := range lines {
		runs, width := parseLine(l, opt.Cols)
		parsed[i] = runs
		widest = max(widest, width)
	}
	cols := opt.Cols
	if cols == 0 {
		cols = widest
	}
	w := 2*padding + float64(cols)*cellWidth
	h := 2*padding + float64(len(lines))*lineHeight

	var b strings.Builder
	fmt.Fprintf(&b, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"%s\" height=\"%s\" viewBox=\"0 0 %s %s\" role=\"img\" aria-labelledby=\"title\">\n",
		num(w), num(h), num(w), num(h))
	fmt.Fprintf(&b, "<title id=\"title\">%s</title>\n", escape(opt.Title))
	fmt.Fprintf(&b, "<rect width=\"%s\" height=\"%s\" rx=\"8\" fill=\"%s\"/>\n", num(w), num(h), defaultBG)

	// Backgrounds first, so the text is drawn over them.
	for row, runs := range parsed {
		for _, r := range runs {
			if _, bg := colours(r.st); bg != defaultBG {
				fmt.Fprintf(&b, "<rect x=\"%s\" y=\"%s\" width=\"%s\" height=\"%s\" fill=\"%s\"/>\n",
					num(padding+float64(r.col)*cellWidth), num(padding+float64(row)*lineHeight),
					num(float64(r.cells)*cellWidth), num(lineHeight), bg)
			}
		}
	}

	b.WriteString("<g font-family=\"ui-monospace, SFMono-Regular, Menlo, Consolas, 'DejaVu Sans Mono', 'Liberation Mono', monospace\" font-size=\"14\" xml:space=\"preserve\">\n")
	for row, runs := range parsed {
		for _, r := range runs {
			drawRun(&b, r, row)
		}
	}
	b.WriteString("</g>\n</svg>\n")
	return b.String()
}

// drawRun draws one run. Box-drawing and block characters become lines and
// rectangles, so borders and bars join up whatever font the viewer has;
// the rest is text.
func drawRun(b *strings.Builder, r *run, row int) {
	fg, _ := colours(r.st)
	top := padding + float64(row)*lineHeight
	var (
		seg      strings.Builder
		segCol   int
		segCells int
	)
	flush := func() {
		text, lead, cells := trimSpaces(seg.String(), segCells)
		if text != "" {
			fmt.Fprintf(b, "<text x=\"%s\" y=\"%s\" textLength=\"%s\" lengthAdjust=\"spacingAndGlyphs\" fill=\"%s\"%s>%s</text>\n",
				num(padding+float64(segCol+lead)*cellWidth), num(top+baseline), num(float64(cells)*cellWidth), fg, attrs(r.st), escape(text))
		}
		seg.Reset()
		segCells = 0
	}

	rs := []rune(r.text.String())
	col := r.col
	for i := 0; i < len(rs); {
		c := rs[i]
		if !isShape(c) {
			if seg.Len() == 0 {
				segCol = col
			}
			seg.WriteRune(c)
			w := runewidth.RuneWidth(c)
			segCells += w
			col += w
			i++
			continue
		}
		flush()
		// A row of the same character is drawn as one shape.
		n := 1
		if c == '─' || c == '█' || c == '░' || c == '▒' || c == '▓' {
			for i+n < len(rs) && rs[i+n] == c {
				n++
			}
		}
		drawShape(b, c, padding+float64(col)*cellWidth, top, n, fg)
		col += n
		i += n
	}
	flush()
}

func isShape(c rune) bool {
	switch c {
	case '─', '│', '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘', '█', '░', '▒', '▓':
		return true
	}
	return false
}

// drawShape draws n copies of c from (x, y), the top left of its first cell.
func drawShape(b *strings.Builder, c rune, x, y float64, n int, fg string) {
	w := float64(n) * cellWidth
	cx, cy := x+cellWidth/2, y+lineHeight/2
	r := cellWidth / 2
	right, bottom := x+cellWidth, y+lineHeight
	line := func(d string) {
		fmt.Fprintf(b, "<path d=\"%s\" stroke=\"%s\" stroke-width=\"1.2\" fill=\"none\"/>\n", d, fg)
	}
	block := func(opacity string) {
		fmt.Fprintf(b, "<rect x=\"%s\" y=\"%s\" width=\"%s\" height=\"%s\" fill=\"%s\"%s/>\n",
			num(x), num(y+2), num(w), num(lineHeight-4), fg, opacity)
	}
	switch c {
	case '─':
		line(fmt.Sprintf("M%s %sH%s", num(x), num(cy), num(x+w)))
	case '│':
		line(fmt.Sprintf("M%s %sV%s", num(cx), num(y), num(bottom)))
	case '╭':
		line(fmt.Sprintf("M%s %sA%s %s 0 0 0 %s %sV%s", num(right), num(cy), num(r), num(r), num(cx), num(cy+r), num(bottom)))
	case '╮':
		line(fmt.Sprintf("M%s %sA%s %s 0 0 1 %s %sV%s", num(x), num(cy), num(r), num(r), num(cx), num(cy+r), num(bottom)))
	case '╰':
		line(fmt.Sprintf("M%s %sV%sA%s %s 0 0 0 %s %s", num(cx), num(y), num(cy-r), num(r), num(r), num(right), num(cy)))
	case '╯':
		line(fmt.Sprintf("M%s %sV%sA%s %s 0 0 1 %s %s", num(cx), num(y), num(cy-r), num(r), num(r), num(x), num(cy)))
	case '┌':
		line(fmt.Sprintf("M%s %sH%sV%s", num(right), num(cy), num(cx), num(bottom)))
	case '┐':
		line(fmt.Sprintf("M%s %sH%sV%s", num(x), num(cy), num(cx), num(bottom)))
	case '└':
		line(fmt.Sprintf("M%s %sV%sH%s", num(cx), num(y), num(cy), num(right)))
	case '┘':
		line(fmt.Sprintf("M%s %sV%sH%s", num(cx), num(y), num(cy), num(x)))
	case '█':
		block("")
	case '▓':
		block(` opacity="0.75"`)
	case '▒':
		block(` opacity="0.5"`)
	case '░':
		block(` opacity="0.25"`)
	}
}

// parseLine splits one line into runs of one style each and returns its
// width in cells. Cells past cols (when cols > 0) are dropped.
func parseLine(line string, cols int) ([]*run, int) {
	var (
		runs []*run
		cur  *run
		st   style
		col  int
	)
	rs := []rune(line)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		if c == 0x1b {
			i = escapeSeq(rs, i, &st)
			continue
		}
		if c < 0x20 || c == 0x7f {
			continue
		}
		width := runewidth.RuneWidth(c)
		if width == 0 {
			// A combining mark or variation selector joins the cell before it.
			if cur != nil {
				cur.text.WriteRune(c)
			}
			continue
		}
		if cols > 0 && col+width > cols {
			break
		}
		if cur == nil || cur.st != st {
			cur = &run{col: col, st: st}
			runs = append(runs, cur)
		}
		cur.text.WriteRune(c)
		cur.cells += width
		col += width
	}
	return runs, col
}

// escapeSeq reads the escape sequence that starts at rs[i], applies it to
// st when it is SGR, and returns the index of its last rune.
func escapeSeq(rs []rune, i int, st *style) int {
	if i+1 >= len(rs) || rs[i+1] != '[' {
		return i + 1 // a two-rune sequence such as ESC 7
	}
	j := i + 2
	for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
		j++
	}
	if j < len(rs) && rs[j] == 'm' {
		applySGR(string(rs[i+2:j]), st)
	}
	return j
}

func applySGR(params string, st *style) {
	if params == "" {
		*st = style{}
		return
	}
	p := strings.FieldsFunc(params, func(r rune) bool { return r == ';' || r == ':' })
	for k := 0; k < len(p); k++ {
		n, err := strconv.Atoi(p[k])
		if err != nil {
			continue
		}
		switch {
		case n == 0:
			*st = style{}
		case n == 1:
			st.bold = true
		case n == 2:
			st.faint = true
		case n == 3:
			st.italic = true
		case n == 4:
			st.underline = true
		case n == 7:
			st.reverse = true
		case n == 22:
			st.bold, st.faint = false, false
		case n == 23:
			st.italic = false
		case n == 24:
			st.underline = false
		case n == 27:
			st.reverse = false
		case n >= 30 && n <= 37:
			st.fg = basic[n-30]
		case n >= 90 && n <= 97:
			st.fg = basic[n-90+8]
		case n == 39:
			st.fg = ""
		case n >= 40 && n <= 47:
			st.bg = basic[n-40]
		case n >= 100 && n <= 107:
			st.bg = basic[n-100+8]
		case n == 49:
			st.bg = ""
		case n == 38 || n == 48:
			c, used := extended(p[k+1:])
			k += used
			if n == 38 {
				st.fg = c
			} else {
				st.bg = c
			}
		}
	}
}

// extended reads "5;n" or "2;r;g;b" and returns the colour and the number
// of parameters it used. A bad colour is "", the default.
func extended(p []string) (string, int) {
	if len(p) == 0 {
		return "", 0
	}
	switch p[0] {
	case "5":
		if len(p) < 2 {
			return "", 1
		}
		n, err := strconv.Atoi(p[1])
		if err != nil || n < 0 || n > 255 {
			return "", 2
		}
		return palette256(n), 2
	case "2":
		if len(p) < 4 {
			return "", len(p)
		}
		var v [3]int
		for i := range v {
			x, err := strconv.Atoi(p[1+i])
			if err != nil || x < 0 || x > 255 {
				return "", 4
			}
			v[i] = x
		}
		return fmt.Sprintf("#%02x%02x%02x", v[0], v[1], v[2]), 4
	}
	return "", 1
}

// palette256 is the xterm 256-colour palette.
func palette256(n int) string {
	switch {
	case n < 16:
		return basic[n]
	case n < 232:
		n -= 16
		level := func(v int) int {
			if v == 0 {
				return 0
			}
			return 55 + 40*v
		}
		return fmt.Sprintf("#%02x%02x%02x", level(n/36), level(n/6%6), level(n%6))
	default:
		g := 8 + 10*(n-232)
		return fmt.Sprintf("#%02x%02x%02x", g, g, g)
	}
}

func colours(st style) (fg, bg string) {
	fg, bg = st.fg, st.bg
	if fg == "" {
		fg = defaultFG
	}
	if bg == "" {
		bg = defaultBG
	}
	if st.reverse {
		fg, bg = bg, fg
	}
	return fg, bg
}

func attrs(st style) string {
	var a strings.Builder
	if st.bold {
		a.WriteString(` font-weight="bold"`)
	}
	if st.faint {
		a.WriteString(` opacity="0.6"`)
	}
	if st.italic {
		a.WriteString(` font-style="italic"`)
	}
	if st.underline {
		a.WriteString(` text-decoration="underline"`)
	}
	return a.String()
}

// trimSpaces drops leading and trailing spaces from a run's text and
// returns the text, the cells dropped in front and the cells left.
func trimSpaces(s string, cells int) (string, int, int) {
	t := strings.TrimLeft(s, " ")
	lead := len(s) - len(t)
	t2 := strings.TrimRight(t, " ")
	trail := len(t) - len(t2)
	return t2, lead, cells - lead - trail
}

func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// num prints a length rounded to two decimals, in its shortest form, so
// the output is stable and free of float noise such as 25.200000000000003.
func num(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

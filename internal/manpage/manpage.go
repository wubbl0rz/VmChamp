// Package manpage turns a guide page (Markdown) into a man page (roff,
// the man macros). It knows the Markdown the guide uses and no more:
// headings, paragraphs, flat lists, fenced code blocks, tables, block
// quotes (GitHub's alerts too), inline code, bold, links and images.
//
// Mapping: ## is a section (.SH, upper case), ### a subsection (.SS),
// #### and deeper a bold line. Code blocks are no-fill (.nf), indented;
// inline code and bold are bold. A link shows its text; a link to
// another page (Page.Link) also goes into SEE ALSO; a web link shows its
// address after the text. Images are left out, and so are HTML comments.
// Tables are no tbl tables but a tagged list, which fits any terminal:
// the first cell is the tag, the second the text. In a table of three or
// more columns each further cell gets a line of its own, after its
// column's heading.
package manpage

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Page is a man page to write.
type Page struct {
	Name     string   // the page's name: vmchamp-start
	Section  int      // 1 commands, 7 topics
	Summary  string   // the NAME line's text after the name
	Synopsis []string // command lines, shown with their leading command words bold
	Date     string   // in the title line; "" for none
	Source   string   // the footer's left: vmchamp 1.2.3
	Manual   string   // the header's centre: vmchamp manual
	From     string   // the guide file, named in a comment
	Markdown string   // the body: no title line (# heading)
	// Link is the man page that a link to target names ("vmchamp-setup(1)"),
	// "" for a link to no page (a web address). Nil: none.
	Link    func(target string) string
	SeeAlso []string // pages SEE ALSO lists first, as Link names them
}

// Render writes p as a man page: the title line, NAME, SYNOPSIS (with
// p.Synopsis), DESCRIPTION (the Markdown up to its first ## heading),
// a section per ## heading, then SEE ALSO.
func Render(p Page) string {
	r := &renderer{link: p.Link}
	for _, s := range p.SeeAlso {
		r.see(s)
	}
	var b strings.Builder
	fmt.Fprintf(&b, ".\\\" Written by vmchamp internal manpages from %s.\n", p.From)
	fmt.Fprintf(&b, ".TH %s %d %s %s %s\n", quote(strings.ToUpper(p.Name)), p.Section, quote(p.Date), quote(p.Source), quote(p.Manual))
	// No hyphenation, no justification (groff takes AD for each paragraph):
	// words and options stay whole, no stretched lines.
	b.WriteString(".nh\n.ds AD l\n.ad l\n.SH NAME\n")
	b.WriteString(escape(p.Name) + " \\- " + escape(p.Summary) + "\n")
	if len(p.Synopsis) > 0 {
		b.WriteString(".SH SYNOPSIS\n.nf\n")
		for _, s := range p.Synopsis {
			b.WriteString(line(synopsis(s)) + "\n")
		}
		b.WriteString(".fi\n")
	}
	body := r.blocks(p.Markdown)
	if !strings.HasPrefix(body, ".SH\n") {
		b.WriteString(".SH DESCRIPTION\n")
	}
	b.WriteString(body)
	var see []string
	for _, s := range r.seeAlso {
		if s != fmt.Sprintf("%s(%d)", p.Name, p.Section) {
			see = append(see, s)
		}
	}
	if len(see) > 0 {
		b.WriteString(".SH SEE ALSO\n")
		for i, s := range see {
			name, sect, _ := strings.Cut(strings.TrimSuffix(s, ")"), "(")
			sep := ","
			if i == len(see)-1 {
				sep = ""
			}
			fmt.Fprintf(&b, ".BR %s (%s)%s\n", escape(name), sect, sep)
		}
	}
	return b.String()
}

// synopsis is a command line in roff: its leading command words bold.
func synopsis(s string) string {
	words := strings.Fields(s)
	n := 0
	for n < len(words) && regexp.MustCompile(`^[a-z][a-z-]*$`).MatchString(words[n]) {
		n++
	}
	if n == 0 {
		return escape(s)
	}
	out := `\fB` + escape(strings.Join(words[:n], " ")) + `\fR`
	if n < len(words) {
		out += " " + escape(strings.Join(words[n:], " "))
	}
	return out
}

type renderer struct {
	link    func(string) string
	seeAlso []string
}

// see adds page to SEE ALSO, once.
func (r *renderer) see(page string) {
	for _, s := range r.seeAlso {
		if s == page {
			return
		}
	}
	r.seeAlso = append(r.seeAlso, page)
}

var (
	reOrdered = regexp.MustCompile(`^(\d+)\.\s+`)
	reImage   = regexp.MustCompile(`^!\[[^\]]*\]\([^)]*\)$`)
	reAlert   = regexp.MustCompile(`^\[!([A-Z]+)\]$`)
)

// listItem is the marker of a list item that line starts and its text;
// marker "" for no item.
func listItem(line string) (marker, text string) {
	if t, ok := strings.CutPrefix(line, "- "); ok {
		return `\(bu`, t
	}
	if t, ok := strings.CutPrefix(line, "* "); ok {
		return `\(bu`, t
	}
	if m := reOrdered.FindStringSubmatch(line); m != nil {
		return m[1] + ".", line[len(m[0]):]
	}
	return "", ""
}

// listItemLine is the marker of a list item that the line l starts, "" for none.
func listItemLine(l string) string {
	m, _ := listItem(strings.TrimSpace(l))
	return m
}

// blockStart tells a line that starts a block other than a paragraph.
func blockStart(line string) bool {
	m, _ := listItem(line)
	return m != "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "```") ||
		strings.HasPrefix(line, "|") || strings.HasPrefix(line, ">") || strings.HasPrefix(line, "<!--") ||
		reImage.MatchString(line)
}

// blocks renders the Markdown md.
func (r *renderer) blocks(md string) string {
	var b strings.Builder
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); {
		l := strings.TrimRight(lines[i], " \t")
		t := strings.TrimSpace(l)
		switch {
		case t == "":
			i++
		case strings.HasPrefix(t, "<!--"):
			for i < len(lines) && !strings.Contains(lines[i], "-->") {
				i++
			}
			i++
		case reImage.MatchString(t):
			i++
		case strings.HasPrefix(t, "```"):
			i++
			b.WriteString(".PP\n.RS 4\n.nf\n")
			for ; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				b.WriteString(codeLine(lines[i]) + "\n")
			}
			i++
			b.WriteString(".fi\n.RE\n")
		case strings.HasPrefix(t, "#"):
			level := len(t) - len(strings.TrimLeft(t, "#"))
			text := r.inline(strings.TrimSpace(t[level:]), true)
			switch level {
			case 1, 2:
				b.WriteString(".SH\n" + line(upper(text)) + "\n")
			case 3:
				b.WriteString(".SS\n" + line(text) + "\n")
			default:
				b.WriteString(".PP\n" + line(`\fB`+text+`\fR`) + "\n")
			}
			i++
		case strings.HasPrefix(t, "|"):
			var rows [][]string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				rows = append(rows, cells(strings.TrimSpace(lines[i])))
			}
			b.WriteString(r.table(rows))
		case strings.HasPrefix(t, ">"):
			var q []string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">"); i++ {
				q = append(q, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")))
			}
			// An alert (> [!CAUTION]) is a paragraph that starts with its
			// kind; any other quote is indented.
			if m := reAlert.FindStringSubmatch(q[0]); m != nil {
				q[0] = "**" + m[1][:1] + strings.ToLower(m[1][1:]) + ":**"
				b.WriteString(r.blocks(strings.Join(q, "\n")))
				continue
			}
			b.WriteString(".RS 4\n" + r.blocks(strings.Join(q, "\n")) + ".RE\n")
		default:
			if marker, _ := listItem(t); marker != "" {
				// A list: its items follow each other, tight (.PD 0).
				for n := 0; i < len(lines); n++ {
					marker, text := listItem(strings.TrimSpace(lines[i]))
					if marker == "" {
						break
					}
					item := []string{text}
					for i++; i < len(lines); i++ {
						l := strings.TrimSpace(lines[i])
						if l == "" || blockStart(l) {
							break
						}
						item = append(item, l)
					}
					width := 2
					if marker != `\(bu` {
						width = 4
					}
					if n == 1 {
						b.WriteString(".PD 0\n")
					}
					fmt.Fprintf(&b, ".IP %s %d\n", marker, width)
					b.WriteString(r.text(item))
					if n > 0 && (i >= len(lines) || listItemLine(lines[i]) == "") {
						b.WriteString(".PD\n")
					}
				}
				continue
			}
			para := []string{t}
			i++
			for ; i < len(lines); i++ {
				n := strings.TrimSpace(lines[i])
				if n == "" || blockStart(n) {
					break
				}
				para = append(para, n)
			}
			b.WriteString(".PP\n" + r.text(para))
		}
	}
	return b.String()
}

// text renders the lines of a paragraph, filled.
func (r *renderer) text(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(line(r.inline(l, false)) + "\n")
	}
	return b.String()
}

// table renders rows as a tagged list (the package's comment); the
// first row is the heading, a row of dashes after it is left out.
func (r *renderer) table(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	head := rows[0]
	rows = rows[1:]
	if len(rows) > 0 && regexp.MustCompile(`^[\s:|-]*$`).MatchString(strings.Join(rows[0], "|")) {
		rows = rows[1:]
	}
	var b strings.Builder
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		b.WriteString(".TP\n" + line(r.inline(row[0], false)) + "\n")
		first := true
		for c := 1; c < len(row); c++ {
			if row[c] == "" {
				continue
			}
			text := r.inline(row[c], false)
			if len(head) > 2 && c < len(head) && head[c] != "" {
				h := []rune(head[c])
				text = `\fI` + escape(string(unicode.ToUpper(h[0]))+string(h[1:])) + `:\fR ` + text
			}
			if !first {
				b.WriteString(".br\n")
			}
			b.WriteString(line(text) + "\n")
			first = false
		}
	}
	b.WriteString(".PP\n")
	return b.String()
}

// cells splits a table row at the | outside inline code.
func cells(row string) []string {
	row = strings.TrimSuffix(strings.TrimPrefix(row, "|"), "|")
	var out []string
	var cur strings.Builder
	code := false
	for _, c := range row {
		switch {
		case c == '`':
			code = !code
			cur.WriteRune(c)
		case c == '|' && !code:
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(c)
		}
	}
	return append(out, strings.TrimSpace(cur.String()))
}

// inline renders a line's inline Markdown: `code` and **bold** bold, links
// by their text, images left out. In a heading (bold already) code
// keeps the font.
func (r *renderer) inline(s string, heading bool) string {
	var b strings.Builder
	bold := `\fB`
	if heading {
		bold = ""
	}
	end := func(f string) string {
		if f == "" {
			return ""
		}
		return `\fR`
	}
	for len(s) > 0 {
		switch {
		case s[0] == '`':
			if j := strings.IndexByte(s[1:], '`'); j >= 0 {
				b.WriteString(bold + escape(s[1:1+j]) + end(bold))
				s = s[j+2:]
				continue
			}
		case strings.HasPrefix(s, "**"):
			if j := strings.Index(s[2:], "**"); j >= 0 {
				inner := r.inline(s[2:2+j], true)
				b.WriteString(bold + inner + end(bold))
				s = s[j+4:]
				continue
			}
		case s[0] == '!' && strings.HasPrefix(s, "!["):
			if _, _, rest, ok := linkAt(s[1:]); ok {
				s = rest
				continue
			}
		case s[0] == '[':
			if text, target, rest, ok := linkAt(s); ok {
				b.WriteString(r.inline(text, heading))
				page := ""
				if r.link != nil {
					page = r.link(target)
				}
				switch {
				case page != "":
					r.see(page)
				case strings.Contains(target, "://") && target != text:
					b.WriteString(" <" + escape(target) + ">")
				}
				s = rest
				continue
			}
		}
		// Plain text up to the next character that may start markup.
		j := strings.IndexAny(s[1:], "`*![")
		if j < 0 {
			j = len(s) - 1
		}
		b.WriteString(escape(s[:j+1]))
		s = s[j+1:]
	}
	return b.String()
}

// linkAt reads a link [text](target) at the start of s.
func linkAt(s string) (text, target, rest string, ok bool) {
	if !strings.HasPrefix(s, "[") {
		return "", "", "", false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				if i+1 >= len(s) || s[i+1] != '(' {
					return "", "", "", false
				}
				j := strings.IndexByte(s[i+2:], ')')
				if j < 0 {
					return "", "", "", false
				}
				return s[1:i], s[i+2 : i+2+j], s[i+3+j:], true
			}
		}
	}
	return "", "", "", false
}

// codeLine is a line of a code block, no-fill: escaped, tabs as spaces,
// an empty line kept by \&.
func codeLine(l string) string {
	l = strings.ReplaceAll(strings.TrimRight(l, " \t"), "\t", "        ")
	if l == "" {
		return `\&`
	}
	return line(escape(l))
}

// escape makes text safe for roff: backslashes, hyphens (as \- so that
// options copy as typed) and characters beyond ASCII (as \[uXXXX]).
func escape(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == '\\':
			b.WriteString(`\e`)
		case c == '-':
			b.WriteString(`\-`)
		case c > unicode.MaxASCII:
			fmt.Fprintf(&b, `\[u%04X]`, c)
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// line makes an output line safe: one that starts with . or ' (a
// request) or a space (a break) starts with \& instead.
func line(s string) string {
	if strings.HasPrefix(s, ".") || strings.HasPrefix(s, "'") || strings.HasPrefix(s, " ") {
		return `\&` + s
	}
	return s
}

// quote is a request's argument in double quotes.
func quote(s string) string {
	return `"` + strings.ReplaceAll(escape(s), `"`, `\(dq`) + `"`
}

// upper is s in upper case, its escapes kept: \fB, \e, \[u00B7] and \-
// stay as they are.
func upper(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			n := 2
			switch {
			case s[i+1] == 'f' && i+2 < len(s):
				n = 3
			case s[i+1] == '[':
				if j := strings.IndexByte(s[i:], ']'); j > 0 {
					n = j + 1
				}
			}
			b.WriteString(s[i : i+n])
			i += n - 1
			continue
		}
		b.WriteString(strings.ToUpper(s[i : i+1]))
	}
	return b.String()
}

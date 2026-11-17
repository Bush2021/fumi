package mailmime

import (
	"strings"
	"unicode"
)

// Block is a run of lines of plain text at one depth of quotation: 0 for
// the sender's own words, 1 for what they quote, and so on.
type Block struct {
	Depth int
	Text  string
}

// Blocks splits plain text by the depth of its quotation, joining the
// lines of format=flowed text (RFC 3676) that were wrapped for sending.
func Blocks(text string, flowed bool) []Block {
	var blocks []Block
	var cur strings.Builder
	depth := -1
	soft := false // the line before ended in a space that flowed text wraps at
	flush := func() {
		if depth >= 0 {
			blocks = append(blocks, Block{Depth: depth, Text: strings.TrimRight(cur.String(), "\n")})
		}
		cur.Reset()
	}
	for line := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
		d := 0
		rest := line
		for strings.HasPrefix(rest, ">") {
			d++
			rest = rest[1:]
			if !flowed {
				rest = strings.TrimPrefix(rest, " ")
			}
		}
		if flowed {
			// Space-stuffing.
			rest = strings.TrimPrefix(rest, " ")
		}
		if d != depth {
			flush()
			depth = d
			soft = false
		} else if !soft && cur.Len() > 0 {
			cur.WriteByte('\n')
		}
		cur.WriteString(rest)
		soft = flowed && strings.HasSuffix(rest, " ") && rest != "-- "
	}
	flush()
	return blocks
}

// Snippet is the start of what a message's sender wrote, on one line, for
// a list: no quotation, nor the line introducing it.
func Snippet(text string, n int) string {
	var b strings.Builder
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, ">") || t == "-- " || t == "--" {
			if t == "-- " || t == "--" {
				break
			}
			continue
		}
		// "On …, … wrote:" just before a quotation.
		if strings.HasSuffix(t, ":") && i+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i+1]), ">") {
			continue
		}
		if t == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strings.Join(strings.FieldsFunc(t, unicode.IsSpace), " "))
		if b.Len() >= n*4 {
			break
		}
	}
	r := []rune(b.String())
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

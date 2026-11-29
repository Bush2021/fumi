package mailmime

import (
	"slices"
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

// Trim leaves out the quotation the blocks of a reply end with, and the
// line introducing it, as "On …, … wrote:". It trims nothing from text that
// quotes alone, or quotes before the sender's last words.
func Trim(blocks []Block) ([]Block, bool) {
	i := len(blocks)
	for i > 0 && blocks[i-1].Depth > 0 {
		i--
	}
	if i == len(blocks) || i == 0 {
		return blocks, false
	}
	out := slices.Clone(blocks[:i])
	last := &out[i-1]
	if lines := strings.Split(last.Text, "\n"); len(lines) > 1 {
		if l := strings.TrimSpace(lines[len(lines)-1]); strings.HasSuffix(l, ":") || strings.HasSuffix(l, "：") {
			last.Text = strings.TrimRight(strings.Join(lines[:len(lines)-1], "\n"), "\n")
		}
	}
	return out, true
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

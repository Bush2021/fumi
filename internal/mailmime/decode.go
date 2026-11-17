package mailmime

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime/quotedprintable"
	"strings"
	"unicode/utf8"

	"github.com/emersion/go-message/charset"
	htmlcharset "golang.org/x/net/html/charset"
)

// Bytes undoes a part's transfer encoding.
func Bytes(p Part, raw []byte) []byte {
	switch p.Encoding {
	case "base64":
		// Senders wrap lines and pad loosely: decode what is there.
		clean := bytes.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
				return -1
			}
			return r
		}, raw)
		clean = bytes.TrimRight(clean, "=")
		out := make([]byte, base64.RawStdEncoding.DecodedLen(len(clean)))
		n, _ := base64.RawStdEncoding.Decode(out, clean)
		return out[:n]
	case "quoted-printable":
		out, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(raw)))
		if err != nil && len(out) == 0 {
			return raw
		}
		return out
	}
	return raw
}

// Text decodes a text part into UTF-8: its transfer encoding, then its
// charset, which an HTML part without one may declare in a meta tag.
func Text(p Part, raw []byte) string {
	b := Bytes(p, raw)
	cs := strings.ToLower(strings.TrimSpace(p.Charset))
	if cs == "" && p.Type == "text/html" {
		if _, name, _ := htmlcharset.DetermineEncoding(b, "text/html"); name != "" && name != "windows-1252" {
			cs = name
		}
	}
	if cs == "" && !utf8.Valid(b) {
		// Unlabeled 8-bit text comes most often from Chinese mailers.
		cs = "gb18030"
	}
	if cs != "" && cs != "utf-8" && cs != "us-ascii" {
		if r, err := charset.Reader(cs, bytes.NewReader(b)); err == nil {
			if out, err := io.ReadAll(r); err == nil {
				b = out
			}
		}
	}
	s := string(b)
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, string(utf8.RuneError))
	}
	return strings.ReplaceAll(s, "\r\n", "\n")
}

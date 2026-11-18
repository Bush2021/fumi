package mailmime

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"strings"

	"github.com/emersion/go-message"
)

// Raw is a whole message, as the Gmail API and Graph give it, read into the
// structure an IMAP server describes: its parts numbered as IMAP numbers
// them, and the content of each, with its transfer encoding undone.
type Raw struct {
	Structure Structure
	// ListUnsubscribe and OneClick are of the message's header: its
	// List-Unsubscribe field, and whether it has List-Unsubscribe-Post.
	ListUnsubscribe string
	OneClick        bool
	content         map[string][]byte
}

// ParseRaw reads a whole message.
func ParseRaw(raw []byte) (*Raw, error) {
	e, err := message.Read(bytes.NewReader(raw))
	if e == nil {
		return nil, err
	}
	r := &Raw{content: map[string][]byte{}}
	r.ListUnsubscribe = strings.Join(strings.Fields(e.Header.Get("List-Unsubscribe")), " ")
	r.OneClick = IsOneClick(e.Header.Get("List-Unsubscribe-Post"))
	r.walk(e, err, nil)
	return r, nil
}

// walk reads a part; err is what reading its header said, as a charset
// go-message does not know, which leaves the text as it came.
func (r *Raw) walk(e *message.Entity, err error, path []int) {
	typ, params, _ := e.Header.ContentType()
	typ = strings.ToLower(typ)
	if mr := e.MultipartReader(); mr != nil {
		for i := 1; ; i++ {
			p, err := mr.NextPart()
			if p == nil {
				return
			}
			r.walk(p, err, append(append([]int(nil), path...), i))
		}
	}
	if len(path) == 0 {
		path = []int{1}
	}
	data, _ := io.ReadAll(e.Body)
	p := Part{Path: path, Type: typ, Charset: params["charset"], Size: uint32(len(data)),
		ContentID: strings.Trim(e.Header.Get("Content-Id"), "<> "), Flowed: strings.EqualFold(params["format"], "flowed")}
	if typ == "" {
		p.Type = "text/plain"
	}
	// go-message turned the text of a charset it knows into UTF-8.
	if strings.HasPrefix(p.Type, "text/") && p.Charset != "" && !message.IsUnknownCharset(err) {
		p.Charset = "utf-8"
	}
	disp, dparams, _ := mime.ParseMediaType(e.Header.Get("Content-Disposition"))
	p.Name = dparams["filename"]
	if p.Name == "" {
		p.Name = params["name"]
	}
	if p.Name != "" {
		if d, err := new(mime.WordDecoder).DecodeHeader(p.Name); err == nil {
			p.Name = d
		}
	}
	r.content[key(p.Path)] = data
	r.Structure.add(p, strings.EqualFold(disp, "attachment"))
}

func key(path []int) string { return fmt.Sprint(path) }

// Content returns a part's content, its transfer encoding undone.
func (r *Raw) Content(p Part) []byte { return r.content[key(p.Path)] }

// Text returns a text part as UTF-8.
func (r *Raw) Text(p Part) string { return Text(p, r.Content(p)) }

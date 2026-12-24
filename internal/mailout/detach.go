package mailout

import (
	"bytes"
	"io"
	"strings"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
)

// File is an attachment or an inline picture taken out of a message.
type File struct {
	Name, Type string
	ContentID  string // without angle brackets, of a picture the HTML shows
	Data       []byte
}

// Detach takes the attachments and the inline pictures out of a message
// Build made, for a server that wants them apart, and returns what is left.
func Detach(raw []byte) ([]byte, []File, error) {
	e, err := message.Read(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	w, err := message.CreateWriter(&buf, e.Header)
	if err != nil {
		return nil, nil, err
	}
	files, err := detach(e, w)
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), files, nil
}

func detach(e *message.Entity, w *message.Writer) ([]File, error) {
	parts := e.MultipartReader()
	if parts == nil {
		_, err := io.Copy(w, e.Body)
		return nil, err
	}
	var files []File
	for {
		p, err := parts.NextPart()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		if disp, _, _ := p.Header.ContentDisposition(); disp == "attachment" || disp == "inline" {
			f := File{ContentID: strings.Trim(p.Header.Get("Content-ID"), "<> ")}
			f.Type, _, _ = p.Header.ContentType()
			if f.Name, err = (&mail.AttachmentHeader{Header: p.Header}).Filename(); err != nil {
				return nil, err
			}
			if f.Data, err = io.ReadAll(p.Body); err != nil {
				return nil, err
			}
			files = append(files, f)
			continue
		}
		pw, err := w.CreatePart(p.Header)
		if err != nil {
			return nil, err
		}
		more, err := detach(p, pw)
		if err != nil {
			return nil, err
		}
		if err := pw.Close(); err != nil {
			return nil, err
		}
		files = append(files, more...)
	}
}

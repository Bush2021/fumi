package backend

import (
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

// maxInline is the largest image an HTML body refers to that the cache
// keeps with it.
const maxInline = 2 << 20

// SaveRaw keeps in the cache what a whole message holds: its structure on
// every copy, its text, its invitation, and the images its HTML shows.
func SaveRaw(st *store.Store, m store.Message, raw []byte) error {
	r, err := mailmime.ParseRaw(raw)
	if err != nil {
		return err
	}
	s := r.Structure
	if err := st.SetStructure(m.Account, m.Remote, s); err != nil {
		return err
	}
	if r.ListUnsubscribe != "" && (r.ListUnsubscribe != m.ListUnsubscribe || r.OneClick != m.OneClick) {
		if err := st.SetUnsubscribe(m.Account, m.Remote, r.ListUnsubscribe, r.OneClick); err != nil {
			return err
		}
	}
	var body store.Body
	if s.Text != nil {
		body.Text = r.Text(*s.Text)
	}
	if s.HTML != nil {
		body.HTML = r.Text(*s.HTML)
	}
	if s.Calendar != nil {
		body.Calendar = r.Text(*s.Calendar)
	}
	var inline []store.Inline
	if s.HTML != nil {
		for _, p := range s.Related {
			if p.Size <= maxInline {
				inline = append(inline, store.Inline{CID: p.ContentID, Type: p.Type, Data: r.Content(p)})
			}
		}
	}
	words := body.Text
	if words == "" {
		words = mailmime.HTMLText(body.HTML)
	}
	copies, err := st.ByRemote(m.Account, m.Remote)
	if err != nil {
		return err
	}
	if len(copies) == 0 {
		copies = []store.Message{m}
	}
	for _, c := range copies {
		if err := st.SaveBody(m.Account, c.ID, body, inline, mailmime.Snippet(words, 200), words); err != nil {
			return err
		}
	}
	return nil
}

// PartOf returns one part of a whole message, decoded.
func PartOf(raw []byte, p mailmime.Part) ([]byte, error) {
	r, err := mailmime.ParseRaw(raw)
	if err != nil {
		return nil, err
	}
	return r.Content(p), nil
}

// Package mailmime reads what a message's MIME structure holds: which parts
// are its text, which are images its HTML refers to, which are attachments,
// and turns the text into what the reader shows.
package mailmime

import (
	"strings"

	"github.com/emersion/go-imap/v2"
)

// Part is a leaf of a message's structure, fetched on its own by its path.
type Part struct {
	Path      []int
	Type      string // lowercase, as "text/html"
	Charset   string
	Encoding  string // lowercase
	Size      uint32
	Name      string
	ContentID string // without angle brackets
	Flowed    bool
}

// Structure is what a message is made of. Text and HTML are nil when the
// message has none.
type Structure struct {
	Text        *Part
	HTML        *Part
	Calendar    *Part  // an invitation, or a reply to one: iCalendar
	Related     []Part // parts with a Content-ID, as images the HTML shows
	Attachments []Part
}

// FromIMAP reads a message's BODYSTRUCTURE.
func FromIMAP(bs imap.BodyStructure) Structure {
	var s Structure
	if bs == nil {
		return s
	}
	bs.Walk(func(path []int, node imap.BodyStructure) bool {
		single, ok := node.(*imap.BodyStructureSinglePart)
		if !ok {
			return true
		}
		// A message of a single part has the path [] for it, which IMAP
		// fetches as part 1.
		if len(path) == 0 {
			path = []int{1}
		}
		p := Part{
			Path:      append([]int(nil), path...),
			Type:      strings.ToLower(single.Type + "/" + single.Subtype),
			Charset:   single.Params["charset"],
			Encoding:  strings.ToLower(single.Encoding),
			Size:      single.Size,
			Name:      single.Filename(),
			ContentID: strings.Trim(single.ID, "<> "),
			Flowed:    strings.EqualFold(single.Params["format"], "flowed"),
		}
		if p.Name == "" {
			p.Name = single.Params["name"]
		}
		attached := false
		if d := single.Disposition(); d != nil && strings.EqualFold(d.Value, "attachment") {
			attached = true
		}
		s.add(p, attached)
		// An attached message's own parts are the attachment's.
		return single.MessageRFC822 == nil
	})
	return s
}

// add files a leaf part where it belongs.
func (s *Structure) add(p Part, attached bool) {
	calendar := p.Type == "text/calendar" || p.Type == "application/ics"
	if calendar && s.Calendar == nil {
		s.Calendar = &p
		// Mail apps send the event as an alternative to the text, and
		// often as invite.ics too, which stays an attachment.
		if !attached && p.Name == "" {
			return
		}
	}
	switch {
	case !attached && p.Name == "" && p.Type == "text/plain" && s.Text == nil:
		s.Text = &p
	case !attached && p.Name == "" && p.Type == "text/html" && s.HTML == nil:
		s.HTML = &p
	case !attached && p.ContentID != "" && strings.HasPrefix(p.Type, "image/"):
		s.Related = append(s.Related, p)
	default:
		s.Attachments = append(s.Attachments, p)
	}
}

// BodyParts are the parts the reader needs to show the message: its text,
// its invitation, and the images its HTML refers to that are no larger than maxRelated.
func (s Structure) BodyParts(maxRelated uint32) []Part {
	var parts []Part
	if s.Text != nil {
		parts = append(parts, *s.Text)
	}
	if s.Calendar != nil {
		parts = append(parts, *s.Calendar)
	}
	if s.HTML != nil {
		parts = append(parts, *s.HTML)
		for _, p := range s.Related {
			if p.Size <= maxRelated {
				parts = append(parts, p)
			}
		}
	}
	return parts
}

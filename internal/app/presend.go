package app

import (
	"regexp"
	"slices"
	"strings"
	"time"

	kit "github.com/Bush2021/mygo-kit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/Bush2021/fumi/locales"
)

// sendCheck is something Send asks about before the message goes.
type sendCheck uint8

const (
	checkSubject sendCheck = 1 << iota
	checkAttachment
)

// sending is a send the user asked for, held while a check asks.
type sending struct {
	at      time.Time
	archive bool      // the thread replied in is archived too
	passed  sendCheck // the checks the user answered with 仍然发送
	mention string    // the words that tell of a file, for checkAttachment
}

var (
	// English words count in every language, as Gmail's reminder counts
	// them.
	attachWords = regexp.MustCompile(`(?i)附件|附上|随附|\battach(?:ed|es|ing|ment|ments)?\b|\benclos(?:ed|ing|ure)\b`)
	fileName    = regexp.MustCompile(`(?i)[\p{L}\p{N}_-]+\.(?:pdf|docx?|xlsx?|pptx?|odt|ods|odp|rtf|csv|txt|zip|rar|7z|png|jpe?g|gif|heic|mp4|mov)\b`)
	// A link's address may name a file the link leads to.
	linkText = regexp.MustCompile(`\S+://\S+|www\.\S+`)
)

// attachMention returns the first words of text that tell of a file sent
// with it, "" when none do.
func attachMention(text string) string {
	text = linkText.ReplaceAllString(text, " ")
	w, f := attachWords.FindStringIndex(text), fileName.FindStringIndex(text)
	switch {
	case w == nil && f == nil:
		return ""
	case f == nil || w != nil && w[0] < f[0]:
		return text[w[0]:w[1]]
	}
	return text[f[0]:f[1]]
}

// checks returns what Send would ask about: no subject, or a file the
// text tells of and the message does not carry, with the words that tell
// of it. Only what the user wrote counts: the quote and the signature are
// apart from it.
func (cm *composer) checks() (sendCheck, string) {
	var c sendCheck
	if strings.TrimSpace(cm.subject.Peek()) == "" {
		c |= checkSubject
	}
	mention := attachMention(strings.TrimSuffix(cm.doc.Text().String(), cm.sig))
	if len(cm.files.Peek()) == 0 && len(cm.inlineImages()) == 0 && mention != "" {
		c |= checkAttachment
	}
	return c, mention
}

// checkDialog asks about what checks found before a message goes.
func (a *App) checkDialog(cm *composer) {
	ui.DialogFor(cm.asking, func(check sendCheck, panel ui.Element) {
		c := ui.Current()
		ui.Column().Style(s.Width(360), s.Gap(16)).Children(func() {
			title, other := locales.ComposeNoSubject(), locales.ComposeAddSubject()
			if check == checkAttachment {
				title, other = locales.ComposeNoAttachment(), locales.ComposeAttachFiles()
			}
			ui.Text(title).Style(s.FontSize(20), s.FontWeight(600))
			if check == checkAttachment {
				ui.Text(locales.ComposeNoAttachmentNote(cm.pending.mention))
			}
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.Button(other).Key("check-other").OnClick(func() {
					cm.asking.Set(0)
					if check == checkAttachment {
						a.pickFiles(cm)
						return
					}
					cm.expanded.Set(true)
					// After the dialog gives the focus back to where it was.
					c.Post(func() {
						if cm.subjectEl.Valid() {
							cm.subjectEl.Focus()
						}
					})
				})
				ui.PrimaryButton(locales.ComposeSendAnyway()).Key("check-send").OnClick(func() {
					cm.asking.Set(0)
					p := cm.pending
					p.passed |= check
					a.sendAs(cm, p)
				})
			})
		})
	})
}

// archiveReplied archives the thread a sent reply was in, its moves due
// when the message goes, so that taking the message back takes them back
// too.
func (a *App) archiveReplied(cm *composer, due time.Time) {
	box, ok := a.archiveBox(cm.home)
	if !ok || cm.thread == 0 {
		return
	}
	cm.archivedIn = 0
	if slices.Contains(a.list.threads.Peek(), cm.thread) {
		_, cm.archivedIn = a.scopeOf(cm.thread)
		a.advance([]int64{cm.thread})
	}
	account, thread := cm.home, cm.thread
	e := a.engine(account)
	go func() {
		targets, err := a.store.Targets(account, 0, []int64{thread})
		var ids []int64
		if err == nil {
			ops := opsFor(verbArchive, targets, 0, box.ID, false, time.Now())
			for i := range ops {
				ops[i].Due = due
			}
			if len(ops) > 0 {
				ids, err = a.store.Enqueue(account, ops)
			}
		}
		if e != nil {
			e.Kick()
		}
		a.post(func() {
			if err != nil {
				a.fail(func() string { return locales.ActionsFailed(errorText(err)) })
				return
			}
			cm.archived = undoPart{account, ids}
		})
	}()
}

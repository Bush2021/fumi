// Package imapsync keeps the cache of an IMAP account in step with its
// server: the mailboxes, the headers of every message, and the bodies of
// the recent ones and of those the user opens.
package imapsync

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/charset"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

// dial connects to a server and signs in.
func dial(ctx context.Context, s config.Server, username, password string, h *imapclient.UnilateralDataHandler) (*imapclient.Client, error) {
	opts := &imapclient.Options{
		TLSConfig:             &tls.Config{ServerName: s.Host},
		UnilateralDataHandler: h,
		WordDecoder:           &mime.WordDecoder{CharsetReader: charset.Reader},
		Dialer:                &net.Dialer{Timeout: 20 * time.Second},
	}
	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	type result struct {
		c   *imapclient.Client
		err error
	}
	done := make(chan result, 1)
	go func() {
		var c *imapclient.Client
		var err error
		switch s.Security {
		case config.StartTLS:
			c, err = imapclient.DialStartTLS(addr, opts)
		case config.Plain:
			c, err = imapclient.DialInsecure(addr, opts)
		default:
			c, err = imapclient.DialTLS(addr, opts)
		}
		if err == nil {
			if err = c.Login(username, password).Wait(); err != nil {
				c.Close()
				var ierr *imap.Error
				if errors.As(err, &ierr) && (ierr.Code == imap.ResponseCodeAuthenticationFailed || ierr.Type == imap.StatusResponseTypeNo) {
					err = fmt.Errorf("%w: %s", backend.ErrAuth, ierr.Text)
				}
			}
		}
		if err == nil && c.Caps().Has(imap.CapQResync) {
			// Refused, the syncs list the UIDs to find what went instead.
			_, _ = c.Enable(imap.CapQResync).Wait()
		}
		done <- result{c, err}
	}()
	select {
	case r := <-done:
		return r.c, r.err
	case <-ctx.Done():
		go func() {
			if r := <-done; r.c != nil {
				r.c.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// Test signs in to a server and out again, to check an account's settings.
func Test(ctx context.Context, s config.Server, username, password string) error {
	c, err := dial(ctx, s, username, password, nil)
	if err != nil {
		return err
	}
	c.Logout().Wait()
	return c.Close()
}

// role tells what a mailbox is for, from its SPECIAL-USE attributes, or
// from the names servers without them give it.
func role(d *imap.ListData) string {
	for _, a := range d.Attrs {
		switch a {
		case imap.MailboxAttrSent:
			return store.RoleSent
		case imap.MailboxAttrDrafts:
			return store.RoleDrafts
		case imap.MailboxAttrTrash:
			return store.RoleTrash
		case imap.MailboxAttrJunk:
			return store.RoleJunk
		case imap.MailboxAttrArchive:
			return store.RoleArchive
		case imap.MailboxAttrAll:
			return store.RoleAll
		case imap.MailboxAttrFlagged:
			return store.RoleFlagged
		}
	}
	if strings.EqualFold(d.Mailbox, "INBOX") {
		return store.RoleInbox
	}
	leaf := d.Mailbox
	if d.Delim != 0 {
		leaf = leaf[strings.LastIndexByte(leaf, byte(d.Delim))+1:]
	}
	switch strings.ToLower(leaf) {
	case "sent", "sent items", "sent messages", "sent mail", "已发送", "已发送邮件":
		return store.RoleSent
	case "drafts", "draft", "草稿", "草稿箱":
		return store.RoleDrafts
	case "trash", "deleted", "deleted items", "deleted messages", "已删除", "已删除邮件":
		return store.RoleTrash
	case "junk", "spam", "junk e-mail", "junk email", "垃圾邮件":
		return store.RoleJunk
	case "archive", "archives", "归档":
		return store.RoleArchive
	}
	return ""
}

// headerFields are the fields of the header the envelope leaves out that
// the cache keeps.
var headerFields = []string{"References", "List-Unsubscribe", "List-Unsubscribe-Post", "List-Id", "Precedence", "Auto-Submitted"}

// fetchHeaders are what a message's sync fetches of it.
var fetchHeaders = &imap.FetchOptions{
	UID: true, Flags: true, Envelope: true, InternalDate: true, RFC822Size: true,
	BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
	BodySection:   []*imap.FetchItemBodySection{{Specifier: imap.PartSpecifierHeader, HeaderFields: headerFields, Peek: true}},
}

// message makes the cache's message of a fetched one.
func message(account string, mailbox int64, buf *imapclient.FetchMessageBuffer) store.Message {
	m := store.Message{
		Account: account, Mailbox: mailbox, UID: uint32(buf.UID), Flags: flags(buf.Flags),
		Size: uint32(buf.RFC822Size), Structure: mailmime.FromIMAP(buf.BodyStructure), Date: buf.InternalDate,
	}
	if e := buf.Envelope; e != nil {
		if !e.Date.IsZero() && e.Date.Year() > 1980 {
			m.Date = e.Date
		}
		m.Subject = e.Subject
		m.MessageID = e.MessageID
		if len(e.InReplyTo) > 0 {
			m.InReplyTo = e.InReplyTo[0]
		}
		if len(e.From) > 0 {
			m.From = address(e.From[0])
		}
		m.Recipients.To = addresses(e.To)
		m.Recipients.Cc = addresses(e.Cc)
		m.Recipients.Bcc = addresses(e.Bcc)
		m.Recipients.ReplyTo = addresses(e.ReplyTo)
	}
	raw := buf.FindBodySection(fetchHeaders.BodySection[0])
	if len(raw) > 0 {
		h, _ := textproto.NewReader(bufio.NewReader(bytes.NewReader(append(raw, '\r', '\n')))).ReadMIMEHeader()
		m.References = messageIDs(h.Get("References"))
		m.ListUnsubscribe = strings.Join(strings.Fields(h.Get("List-Unsubscribe")), " ")
		m.OneClick = mailmime.IsOneClick(h.Get("List-Unsubscribe-Post"))
		m.Kind = store.KindOf(m.From.Addr, m.ListUnsubscribe, h.Get("List-Id"), h.Get("Precedence"), h.Get("Auto-Submitted"))
	} else {
		m.Kind = store.KindOf(m.From.Addr, "", "", "", "")
	}
	return m
}

func address(a imap.Address) store.Address {
	return store.Address{Name: strings.TrimSpace(a.Name), Addr: strings.ToLower(a.Addr())}
}

func addresses(list []imap.Address) []store.Address {
	var out []store.Address
	for _, a := range list {
		if a.IsGroupStart() || a.IsGroupEnd() {
			continue
		}
		out = append(out, address(a))
	}
	return out
}

// messageIDs reads the IDs of a References field, without angle brackets.
func messageIDs(s string) []string {
	var ids []string
	for {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			return ids
		}
		j := strings.IndexByte(s[i:], '>')
		if j < 0 {
			return ids
		}
		if id := strings.TrimSpace(s[i+1 : i+j]); id != "" {
			ids = append(ids, id)
		}
		s = s[i+j+1:]
	}
}

func flags(list []imap.Flag) store.Flags {
	var f store.Flags
	for _, fl := range list {
		switch fl {
		case imap.FlagSeen:
			f |= store.Seen
		case imap.FlagFlagged:
			f |= store.Flagged
		case imap.FlagAnswered:
			f |= store.Answered
		case imap.FlagDraft:
			f |= store.Draft
		case imap.FlagDeleted:
			f |= store.Deleted
		}
	}
	return f
}

// Package backend is what the app asks of an account's engine, whichever
// way it reaches the server: IMAP and SMTP, the Gmail API or Microsoft
// Graph. An engine keeps the cache in step with the server and makes the
// ops the user queued there.
package backend

import (
	"context"
	"errors"

	"github.com/Bush2021/fumi/internal/mailmime"
	"github.com/Bush2021/fumi/internal/store"
)

// State is what an engine is doing.
type State int

const (
	Connecting State = iota
	Syncing
	Ready   // in step with the server, waiting for news
	Offline // the server cannot be reached; it tries again
	Failed  // the server refused the account's sign-in
)

// Status is an engine's state, with the error that put it there.
type Status struct {
	State State
	Err   error
}

var (
	// ErrAuth is a server's refusal of the account's sign-in.
	ErrAuth = errors.New("the server refused the sign-in")
	// ErrNoMailbox is an account without a mailbox of the role asked for.
	ErrNoMailbox = errors.New("the account has no such mailbox")
	// ErrPermanent marks a failure to send that trying again does not
	// mend, as a recipient refused.
	ErrPermanent = errors.New("permanent failure")
	// ErrNoSMTP is an IMAP account whose SMTP server is not known.
	ErrNoSMTP = errors.New("the account has no SMTP server")
	// ErrMailboxGone is a move to a mailbox deleted on the server since.
	ErrMailboxGone = errors.New("the mailbox to move to is gone")
)

// Engine syncs one account. Run it on a goroutine of its own; the other
// methods may be called from any goroutine.
type Engine interface {
	// Run syncs until ctx is done, connecting again after errors.
	Run(ctx context.Context)
	// Wake syncs every mailbox now, and signs in again after a failure.
	Wake()
	// Kick makes the ops enqueued since it last looked, or waits for them
	// to be due.
	Kick()
	// FetchBody fetches the body of a message the user opens into the
	// cache.
	FetchBody(ctx context.Context, m store.Message) error
	// FetchPart fetches one part of a message, decoded.
	FetchPart(ctx context.Context, m store.Message, p mailmime.Part) ([]byte, error)
	// FetchRaw fetches a whole message as the server keeps it.
	FetchRaw(ctx context.Context, m store.Message) ([]byte, error)
	// SaveDraft keeps a draft on the server, replacing its earlier copies,
	// found by its Message-ID (without angle brackets).
	SaveDraft(ctx context.Context, messageID string, raw []byte) error
	// DiscardDraft deletes the copies of a draft from the server.
	DiscardDraft(ctx context.Context, messageID string) error
	// Send submits a message: raw as it goes out, copy with its Bcc
	// header. A failure trying again does not mend wraps ErrPermanent.
	Send(ctx context.Context, from string, rcpt []string, raw, copy []byte) error
	// KeepSent keeps the copy of a message sent in the Sent mailbox, where
	// the server does not by itself.
	KeepSent(ctx context.Context, copy []byte) error
	// CreateMailbox makes a mailbox named name, inside the mailbox parent,
	// or at the top with parent 0.
	CreateMailbox(ctx context.Context, parent int64, name string) error
	// RenameMailbox gives a mailbox another name in the same place, its
	// mailboxes with it.
	RenameMailbox(ctx context.Context, id int64, name string) error
	// DeleteMailbox deletes a mailbox and the mailboxes inside it.
	DeleteMailbox(ctx context.Context, id int64) error
	// Search asks the server for the messages a search typed finds, in
	// their bodies too, and returns those the cache has.
	Search(ctx context.Context, query string) ([]int64, error)
}

// Permanent tells a failure to send that trying again does not mend.
func Permanent(err error) bool {
	return errors.Is(err, ErrPermanent) || errors.Is(err, ErrAuth) || errors.Is(err, ErrNoSMTP)
}

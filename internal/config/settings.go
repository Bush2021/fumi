package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Settings are the user's choices that are not of an account, in
// settings.json.
type Settings struct {
	path string
	// Theme is "system", "light" or "dark".
	Theme string
	// ListWidth is the width of the list of threads beside the reader.
	ListWidth float32
	// AskRemote asks before a message loads its remote images, which tells
	// the sender it was read; RemoteFrom are the senders it does not ask for.
	AskRemote  bool `json:",omitempty"`
	RemoteFrom []string
	// The OAuth clients the user registered for signing in to Gmail and to
	// Microsoft accounts. Google's "Desktop app" secret is not secret: an
	// installed app cannot keep it.
	GoogleClientID, GoogleClientSecret string
	MicrosoftClientID                  string
	// OneInbox shows an inbox in one list, without the tabs of categories.
	OneInbox bool `json:",omitempty"`
	// Quiet turns off the notifications of new mail in 重要.
	Quiet bool
	// SendArchive offers 发送并归档 in replies, as Gmail's setting does.
	SendArchive bool `json:",omitempty"`
	// ReadAfter is how many seconds a thread is open before it is marked
	// read: 0 at once, below 0 never.
	ReadAfter int `json:",omitempty"`
	// UndoSend is how many seconds a message sent waits in the outbox, for
	// the user to take it back: 5, 10, 20 or 30, 0 for 5.
	UndoSend int `json:",omitempty"`
	// Answers are the user's answers to invitations, by account ID and the
	// event's UID.
	Answers map[string]Answer
	// Categories are the inbox tabs the user chose for senders, by address:
	// "important", "notifications", "newsletters" or "other".
	Categories map[string]string
	// Unsubscribed are the senders whose lists the user left, by address.
	Unsubscribed []string `json:",omitempty"`
	// Blocked are the senders whose mail goes to the junk, by address.
	Blocked []string `json:",omitempty"`
	// Snoozed are the threads put away until a time.
	Snoozed []Snooze `json:",omitempty"`
	// Reminders are the messages sent to be told of if no reply comes.
	Reminders []Reminder `json:",omitempty"`
	// Muted are the threads whose later mail skips the inbox.
	Muted []Mute `json:",omitempty"`
	// Rules are what the user asked done to new mail of the inbox, in order.
	Rules []Rule `json:",omitempty"`
	// Searches are the searches the user saved, which the sidebar lists.
	Searches []SavedSearch `json:",omitempty"`
	// Folded are the sections of the sidebar the user folded, by account ID,
	// "all:" for every account's.
	Folded []string `json:",omitempty"`
	// HiddenCalendars are the calendars the 日历 page leaves out, as the
	// account's ID and the calendar's path, a space between, or as a
	// subscription's ID.
	HiddenCalendars []string `json:",omitempty"`
	// Subscriptions are the calendars read from an address, of no account.
	Subscriptions []Subscription `json:",omitempty"`
}

// Subscription is a calendar read from an address. The address holds a
// secret token, as Canvas's feeds do, and is kept with the passwords, by
// SecretKey.
type Subscription struct {
	ID    string
	Name  string `json:",omitempty"` // the user's; "" shows the calendar's own
	Color string
}

func (s Subscription) SecretKey() string { return "subscription/" + s.ID }

// NewSubscription makes a subscription with a new ID.
func NewSubscription(name, color string) Subscription {
	return Subscription{ID: newID(), Name: name, Color: color}
}

// Snooze is a thread put away in an account's Snoozed mailbox, by the
// Message-IDs of its messages, which go back to the inbox at Until.
type Snooze struct {
	Account    string
	MessageIDs []string
	Until      time.Time
}

// Reminder is a message sent, by its Message-ID, to be told of at Due if
// no one has replied by then.
type Reminder struct {
	Account   string
	MessageID string
	Subject   string
	Sent      time.Time
	Due       time.Time
	Told      bool `json:",omitempty"` // its notification showed
}

// Mute is a thread muted at At, by the Message-IDs of its messages.
type Mute struct {
	Account    string
	MessageIDs []string
	At         time.Time
}

// Rule does its actions to the mail a search finds as it comes to the
// inbox of Account, or of every account when it is "". It moves to Folder,
// a mailbox of Account by name, or to the archive.
type Rule struct {
	ID      string // when it was made, in nanoseconds
	Query   string
	Account string    `json:",omitempty"`
	Folder  string    `json:",omitempty"`
	Archive bool      `json:",omitempty"`
	Read    bool      `json:",omitempty"`
	Star    bool      `json:",omitempty"`
	Quiet   bool      `json:",omitempty"`
	Since   time.Time // mail dated before was there before the rule
}

// SavedSearch is a search the user named.
type SavedSearch struct {
	Name, Query string
}

// Answer is the user's answer to an invitation: its PARTSTAT, and the
// SEQUENCE of the event answered, as a changed event asks again.
type Answer struct {
	Status   string
	Sequence int
}

// LoadSettings reads the settings in dir, the defaults when there are none.
func LoadSettings(dir string) (*Settings, error) {
	s := &Settings{path: filepath.Join(dir, "settings.json"), Theme: "system", ListWidth: 380}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, s)
}

func (s *Settings) Save() error { return writeJSON(s.path, s) }

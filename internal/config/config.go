// Package config keeps the accounts Fumi reads, in accounts.json in the
// user data directory. Their passwords are in the system's credential
// store, or in secrets.json of a profile folder (SecretFile).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Security is how a connection to a server is protected.
type Security string

const (
	TLS      Security = "tls"      // TLS from the start, as on port 993
	StartTLS Security = "starttls" // upgraded with STARTTLS, as on port 143
	Plain    Security = "none"     // only for a server on this computer
)

// Server is where a protocol of an account connects.
type Server struct {
	Host     string
	Port     int
	Security Security
}

// Kinds of accounts, by how Fumi reaches their mail.
const (
	KindIMAP  = ""      // IMAP and SMTP, with a password
	KindGmail = "gmail" // the Gmail API, signed in with Google
	KindGraph = "graph" // Microsoft Graph, signed in with Microsoft
)

// Account is a mailbox the user reads.
type Account struct {
	ID       string // stable, for the cache and the credential store
	Kind     string `json:",omitempty"`
	Name     string // the user's name, as their mail shows it
	Email    string
	Username string // to sign in with, often the address
	IMAP     Server
	SMTP     Server // where mail is sent, with the same user name and password
	// Signature is the HTML the composer puts below what the user writes.
	Signature string `json:",omitempty"`
	// Aliases are the other addresses the account sends from, as the
	// server knows them: Gmail's "Send mail as", a domain's other
	// addresses.
	Aliases []Identity `json:",omitempty"`
	// Color marks the account's threads in the unified inbox, as #rrggbb.
	Color string `json:",omitempty"`
	// Short names the account beside its threads in lists of every
	// account's, as "Work".
	Short string `json:",omitempty"`
	// CalDAV is where an IMAP account's calendars are found: the server's
	// address, a principal or a calendar. Empty, it is looked for from the
	// address's domain.
	CalDAV string `json:",omitempty"`
}

// Colors are those accounts take, in turn, until the user chooses another.
var Colors = []string{"#3b82f6", "#f97316", "#10b981", "#a855f7", "#ef4444", "#eab308", "#06b6d4", "#ec4899"}

// nextColor is the first of Colors no account has.
func (a *Accounts) nextColor() string {
	for _, c := range Colors {
		if !slices.ContainsFunc(a.List, func(acc Account) bool { return strings.EqualFold(acc.Color, c) }) {
			return c
		}
	}
	return Colors[len(a.List)%len(Colors)]
}

// Identity is an address mail is sent from, with the name it shows.
type Identity struct {
	Name, Email string
}

// Identities returns the account's own address, then its aliases.
func (a Account) Identities() []Identity {
	return append([]Identity{{a.Name, a.Email}}, a.Aliases...)
}

// Identity returns the account's identity of an address, its own when it
// has none of it.
func (a Account) Identity(email string) Identity {
	for _, id := range a.Aliases {
		if strings.EqualFold(id.Email, email) {
			return id
		}
	}
	return Identity{a.Name, a.Email}
}

// Label is how the sidebar names the account.
func (a Account) Label() string {
	if a.Email != "" {
		return a.Email
	}
	return a.Username
}

// SecretKey is the key in the credential store of the account's password,
// or of its OAuth token.
func (a Account) SecretKey() string { return "account/" + a.ID }

// Accounts are the accounts of accounts.json.
type Accounts struct {
	path string
	List []Account
}

const fileName = "accounts.json"

// Load reads the accounts in dir, none when the file is not there.
func Load(dir string) (*Accounts, error) {
	a := &Accounts{path: filepath.Join(dir, fileName)}
	b, err := ReadFile(a.path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &a.List); err != nil {
		return nil, err
	}
	for i := range a.List {
		if a.List[i].Color == "" {
			a.List[i].Color = a.nextColor()
		}
	}
	return a, nil
}

// Save writes the accounts, replacing the file whole.
func (a *Accounts) Save() error { return writeJSON(a.path, a.List) }

// Add adds an account, giving it an ID.
func (a *Accounts) Add(acc Account) Account {
	acc.ID = newID()
	acc.Color = a.nextColor()
	a.List = append(a.List, acc)
	return acc
}

func newID() string {
	var b [6]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Remove removes the account of an ID.
func (a *Accounts) Remove(id string) {
	a.List = slices.DeleteFunc(a.List, func(acc Account) bool { return acc.ID == id })
}

// Domain is the part of an address after its @.
func Domain(email string) string {
	_, d, _ := strings.Cut(email, "@")
	return strings.ToLower(strings.TrimSpace(d))
}

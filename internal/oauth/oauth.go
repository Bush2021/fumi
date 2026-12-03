// Package oauth signs an account in with its provider in the browser, as
// an installed app does (RFC 8252): the provider's page comes back to a
// listener on this computer with a code, which PKCE ties to this sign-in.
package oauth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo/i18n"
	"golang.org/x/oauth2"

	"github.com/Bush2021/fumi/locales"
)

// Provider is a service an account signs in with.
type Provider struct {
	Config oauth2.Config
	// Host is the host of the redirect URI, its port the listener's:
	// Google asks for 127.0.0.1, Microsoft registers localhost.
	Host string
	// Options are extra parameters of the sign-in page.
	Options []oauth2.AuthCodeOption
}

// Configured tells a provider Fumi has a client ID for.
func (p Provider) Configured() bool { return p.Config.ClientID != "" }

// Google is Gmail's sign-in, for the Gmail API and Google Calendar's
// CalDAV, with the client the user registered.
func Google(clientID, secret string) Provider {
	return Provider{
		Config: oauth2.Config{
			ClientID: clientID, ClientSecret: secret,
			Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token",
				AuthStyle: oauth2.AuthStyleInParams},
			Scopes: []string{"https://www.googleapis.com/auth/gmail.modify", "https://www.googleapis.com/auth/calendar"},
		},
		Host: "127.0.0.1",
		// A refresh token comes only with offline access, and again only
		// when the user is asked again.
		Options: []oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent")},
	}
}

// Microsoft is the sign-in of Outlook.com and Microsoft 365, for Graph,
// with the client the user registered.
func Microsoft(clientID string) Provider {
	return Provider{
		Config: oauth2.Config{
			ClientID: clientID,
			Endpoint: oauth2.Endpoint{AuthURL: "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
				TokenURL: "https://login.microsoftonline.com/common/oauth2/v2.0/token", AuthStyle: oauth2.AuthStyleInParams},
			Scopes: []string{"offline_access", "https://graph.microsoft.com/Mail.ReadWrite", "https://graph.microsoft.com/Mail.Send",
				"https://graph.microsoft.com/User.Read"},
		},
		Host:    "localhost",
		Options: []oauth2.AuthCodeOption{oauth2.SetAuthURLParam("prompt", "select_account")},
	}
}

// ErrDenied is a sign-in the user or the provider turned down.
var ErrDenied = errors.New("oauth: the sign-in was turned down")

// SignIn shows the provider's sign-in page with open, as the system's
// browser, and returns the token it gives once the user signed in. client
// is the HTTP client of the token request.
func SignIn(ctx context.Context, p Provider, open func(url string) error, client *http.Client) (*oauth2.Token, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	listeners := []net.Listener{ln}
	// A browser may try localhost over IPv6 first.
	if p.Host == "localhost" {
		if ln6, err := net.Listen("tcp", "[::1]:"+strconv.Itoa(port)); err == nil {
			listeners = append(listeners, ln6)
		}
	}
	cfg := p.Config
	cfg.RedirectURL = "http://" + p.Host + ":" + strconv.Itoa(port) + "/"
	state := random()
	verifier := oauth2.GenerateVerifier()
	type result struct {
		code string
		err  error
	}
	done := make(chan result, 1)
	var once sync.Once
	finish := func(r result) { once.Do(func() { done <- r }) }
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != state {
			http.Error(w, "unknown sign-in", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if e := q.Get("error"); e != "" {
			fmt.Fprint(w, page(locales.OauthNotSignedIn(), locales.OauthNotSignedInBody()))
			finish(result{err: fmt.Errorf("%w: %s %s", ErrDenied, e, q.Get("error_description"))})
			return
		}
		fmt.Fprint(w, page(locales.OauthSignedIn(), locales.OauthSignedInBody()))
		finish(result{code: q.Get("code")})
	})}
	for _, l := range listeners {
		go srv.Serve(l)
	}
	defer srv.Close()
	opts := append([]oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier)}, p.Options...)
	if err := open(cfg.AuthCodeURL(state, opts...)); err != nil {
		return nil, err
	}
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if r.err != nil {
		return nil, r.err
	}
	if client != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
	}
	return cfg.Exchange(ctx, r.code, oauth2.VerifierOption(verifier))
}

func page(title, text string) string {
	lang := i18n.Locale()
	if lang == "" {
		lang = "en"
	}
	return "<!DOCTYPE html><html lang=\"" + html.EscapeString(lang) + "\"><head><meta charset=\"utf-8\"><title>Fumi</title></head>" +
		"<body style=\"font:16px system-ui,sans-serif;margin:15vh auto;max-width:28em;text-align:center\">" +
		"<h1 style=\"font-size:22px\">" + html.EscapeString(title) + "</h1><p>" + html.EscapeString(text) + "</p></body></html>"
}

func random() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Source gives an account's access tokens, refreshing them with its
// refresh token, and keeps each token it gets with save: Microsoft gives a
// new refresh token with each.
type Source struct {
	mu   sync.Mutex
	base oauth2.TokenSource
	last *oauth2.Token
	save func(*oauth2.Token) error
}

// NewSource returns the source of an account's tokens; client is the HTTP
// client of the token requests.
func NewSource(p Provider, t *oauth2.Token, client *http.Client, save func(*oauth2.Token) error) *Source {
	ctx := context.Background()
	if client != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
	}
	return &Source{base: p.Config.TokenSource(ctx, t), last: t, save: save}
}

// ErrRevoked is a refresh token the provider no longer takes: the user
// signs in again.
var ErrRevoked = errors.New("oauth: the sign-in has expired or was revoked")

// Token returns a valid access token.
func (s *Source) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.base.Token()
	if err != nil {
		if re, ok := errors.AsType[*oauth2.RetrieveError](err); ok && (re.ErrorCode == "invalid_grant" || re.ErrorCode == "invalid_client" || re.ErrorCode == "unauthorized_client") {
			return nil, fmt.Errorf("%w: %v", ErrRevoked, err)
		}
		return nil, err
	}
	if s.last == nil || t.AccessToken != s.last.AccessToken || t.RefreshToken != s.last.RefreshToken {
		s.last = t
		if s.save != nil {
			if err := s.save(t); err != nil {
				return nil, err
			}
		}
	}
	return t, nil
}

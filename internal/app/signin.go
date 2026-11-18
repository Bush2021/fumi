package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/oauth2"

	"github.com/Bush2021/fumi/internal/backend"
	"github.com/Bush2021/fumi/internal/config"
	"github.com/Bush2021/fumi/internal/gmail"
	"github.com/Bush2021/fumi/internal/graph"
	"github.com/Bush2021/fumi/internal/imapsync"
	"github.com/Bush2021/fumi/internal/oauth"
)

// provider is the sign-in of an account kind, with the client the user
// set in Settings.
func (a *App) provider(kind string) oauth.Provider {
	s := a.settings
	return providerOf(kind, client{s.GoogleClientID, s.GoogleClientSecret}, client{s.MicrosoftClientID, ""})
}

// client is an OAuth client the user registered.
type client struct{ ID, Secret string }

func providerOf(kind string, google, microsoft client) oauth.Provider {
	if kind == config.KindGmail {
		return oauth.Google(strings.TrimSpace(google.ID), strings.TrimSpace(google.Secret))
	}
	return oauth.Microsoft(strings.TrimSpace(microsoft.ID))
}

// kept is what the credential store holds of an OAuth account: its token,
// and the client it was given to, which alone can refresh it, whatever
// Settings says now.
type kept struct {
	Token        *oauth2.Token
	ClientID     string
	ClientSecret string `json:",omitempty"`
}

// kindName names a kind of account for the user.
func kindName(kind string) string {
	switch kind {
	case config.KindGmail:
		return "Gmail"
	case config.KindGraph:
		return "Microsoft"
	}
	return "IMAP"
}

// newEngine makes the engine of an account, by its kind.
func (a *App) newEngine(acc config.Account, r *running) backend.Engine {
	status := func(s backend.Status) { a.update(func() { r.status = s }) }
	refused := func(err error) {
		a.update(func() { a.notice = "服务器没有接受这个改动：" + errorText(err) })
	}
	metered := func() bool { return mygo.Network.Status().Metered }
	switch acc.Kind {
	case config.KindGmail:
		return gmail.New(gmail.Config{Account: acc, Tokens: a.tokens(acc), HTTP: a.http, Store: a.store,
			Metered: metered, Status: status, Refused: refused})
	case config.KindGraph:
		return graph.New(graph.Config{Account: acc, Tokens: a.tokens(acc), HTTP: a.http, Store: a.store,
			Metered: metered, Status: status, Refused: refused})
	}
	return imapsync.New(imapsync.Config{
		Account: acc,
		Password: func() (string, error) {
			b, err := mygo.Secrets.Get(acc.SecretKey())
			return string(b), err
		},
		SMTP: func() config.Server {
			return onMain(a, func() config.Server {
				cur, _ := a.account(acc.ID)
				return cur.SMTP
			})
		},
		Store: a.store, Metered: metered, Status: status, Refused: refused,
	})
}

// tokens gives an OAuth account's access tokens, keeping each new one in
// the credential store.
func (a *App) tokens(acc config.Account) oauth2.TokenSource {
	b, err := mygo.Secrets.Get(acc.SecretKey())
	var k kept
	if err == nil {
		err = json.Unmarshal(b, &k)
	}
	if err != nil || k.Token == nil || k.Token.RefreshToken == "" {
		return failing{fmt.Errorf("%w: no token kept: %v", oauth.ErrRevoked, err)}
	}
	c := client{k.ClientID, k.ClientSecret}
	p := providerOf(acc.Kind, c, c)
	return oauth.NewSource(p, k.Token, a.http, func(t *oauth2.Token) error { return saveToken(acc, p, t) })
}

func saveToken(acc config.Account, p oauth.Provider, t *oauth2.Token) error {
	// Credential Manager keeps at most 2560 bytes, which a Microsoft access
	// token and refresh token can pass together. The refresh token is
	// enough: it gets a new access token at start.
	t = &oauth2.Token{RefreshToken: t.RefreshToken, TokenType: t.TokenType}
	b, err := json.Marshal(kept{Token: t, ClientID: p.Config.ClientID, ClientSecret: p.Config.ClientSecret})
	if err != nil {
		return err
	}
	return mygo.Secrets.Set(acc.SecretKey(), b)
}

// failing is a token source that fails, for an account whose sign-in is
// gone: its engine says so, and the user signs in again.
type failing struct{ err error }

func (f failing) Token() (*oauth2.Token, error) { return nil, f.err }

// signIn signs an account in with Google or Microsoft in the browser: a new
// one from the add-account dialog, or again the account of id.
func (a *App) signIn(kind, id string) {
	f := &a.form
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	if id == "" {
		f.busy, f.err, f.step, f.cancel = true, "", "在浏览器里登录…", cancel
	} else {
		a.signing = id
	}
	p := a.provider(kind)
	go func() {
		defer cancel()
		tok, err := oauth.SignIn(ctx, p, mygo.Shell.OpenExternal, a.http)
		var prof graph.Profile
		if err == nil {
			src := oauth2.StaticTokenSource(tok)
			if kind == config.KindGmail {
				prof.Email, err = gmail.Email(ctx, a.http, src, "")
			} else {
				prof, err = graph.Me(ctx, a.http, src, "")
			}
		}
		a.update(func() {
			if id != "" {
				a.signing = ""
				if err == nil {
					err = a.signedInAgain(id, prof.Email, p, tok)
				}
				if err != nil {
					a.notice = "没能重新登录：" + signInError(err)
				}
				return
			}
			f.busy, f.cancel = false, nil
			if err == nil {
				err = a.addSignedIn(kind, prof, p, tok)
			}
			if err != nil {
				f.err = signInError(err)
				return
			}
			f.open = false
		})
	}()
}

func signInError(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "登录取消了。"
	case errors.Is(err, context.DeadlineExceeded):
		return "等了 5 分钟，浏览器里的登录还没有完成。"
	case errors.Is(err, oauth.ErrDenied):
		return "登录被拒绝了：" + err.Error()
	}
	return errorText(err)
}

// addSignedIn keeps an account just signed in.
func (a *App) addSignedIn(kind string, prof graph.Profile, p oauth.Provider, tok *oauth2.Token) error {
	if prof.Email == "" {
		return errors.New("没有拿到这个账户的邮箱地址。")
	}
	if slices.ContainsFunc(a.accounts.List, func(acc config.Account) bool { return strings.EqualFold(acc.Email, prof.Email) && acc.Kind == kind }) {
		return errors.New(prof.Email + " 已经添加过了。")
	}
	acc := a.accounts.Add(config.Account{Kind: kind, Name: prof.Name, Email: prof.Email, Username: prof.Email})
	if err := saveToken(acc, p, tok); err != nil {
		a.accounts.Remove(acc.ID)
		return fmt.Errorf("登录凭据没能存进凭据管理器：%w", err)
	}
	if err := a.accounts.Save(); err != nil {
		a.accounts.Remove(acc.ID)
		mygo.Secrets.Delete(acc.SecretKey())
		return fmt.Errorf("账户没能保存：%w", err)
	}
	a.startEngine(acc)
	a.nav = ""
	a.reload()
	return nil
}

// signedInAgain keeps the new token of an account whose sign-in had gone,
// and starts its engine again.
func (a *App) signedInAgain(id, email string, p oauth.Provider, tok *oauth2.Token) error {
	acc, ok := a.account(id)
	if !ok {
		return errors.New("这个账户已经移除了。")
	}
	if !strings.EqualFold(email, acc.Email) {
		return fmt.Errorf("登录的是 %s，不是 %s。", email, acc.Email)
	}
	if err := saveToken(acc, p, tok); err != nil {
		return err
	}
	if r, ok := a.engines[id]; ok {
		r.cancel()
	}
	a.startEngine(acc)
	return nil
}

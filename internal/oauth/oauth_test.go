package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// fakeProvider signs in at once, and checks the PKCE verifier.
func fakeProvider(t *testing.T) (*httptest.Server, *int) {
	var challenge string
	refreshes := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		challenge = q.Get("code_challenge")
		if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cid" {
			t.Errorf("auth %v", q)
		}
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=c0de&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "c0de" || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "a1", "refresh_token": "r1", "token_type": "Bearer", "expires_in": 3600})
		case "refresh_token":
			if r.Form.Get("refresh_token") == "dead" {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			refreshes++
			json.NewEncoder(w).Encode(map[string]any{"access_token": "a2", "refresh_token": "r2", "token_type": "Bearer", "expires_in": 3600})
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &refreshes
}

func provider(srv *httptest.Server) Provider {
	return Provider{Config: oauth2.Config{ClientID: "cid", Endpoint: oauth2.Endpoint{AuthURL: srv.URL + "/auth", TokenURL: srv.URL + "/token",
		AuthStyle: oauth2.AuthStyleInParams}, Scopes: []string{"mail"}}, Host: "localhost"}
}

func TestSignIn(t *testing.T) {
	srv, refreshes := fakeProvider(t)
	p := provider(srv)
	// The browser: it follows the provider's redirect to the listener.
	open := func(u string) error {
		go func() {
			resp, err := http.Get(u)
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tok, err := SignIn(ctx, p, open, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "a1" || tok.RefreshToken != "r1" {
		t.Fatalf("%+v", tok)
	}

	// Expired, it refreshes, and keeps the new refresh token.
	tok.Expiry = time.Now().Add(-time.Minute)
	var saved *oauth2.Token
	s := NewSource(p, tok, srv.Client(), func(t *oauth2.Token) error { saved = t; return nil })
	got, err := s.Token()
	if err != nil || got.AccessToken != "a2" || saved == nil || saved.RefreshToken != "r2" || *refreshes != 1 {
		t.Fatalf("%+v %+v %v", got, saved, err)
	}
	if _, err := s.Token(); err != nil || *refreshes != 1 {
		t.Errorf("a valid token was refreshed again")
	}

	dead := NewSource(p, &oauth2.Token{RefreshToken: "dead", Expiry: time.Now().Add(-time.Minute)}, srv.Client(), nil)
	if _, err := dead.Token(); !errors.Is(err, ErrRevoked) {
		t.Errorf("revoked: %v", err)
	}
}

func TestSignInDenied(t *testing.T) {
	p := Provider{Config: oauth2.Config{ClientID: "cid", Endpoint: oauth2.Endpoint{AuthURL: "http://example.invalid/auth"}}, Host: "127.0.0.1"}
	open := func(u string) error {
		q, _ := url.Parse(u)
		go http.Get(q.Query().Get("redirect_uri") + "?error=access_denied&state=" + q.Query().Get("state"))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := SignIn(ctx, p, open, nil); !errors.Is(err, ErrDenied) {
		t.Errorf("%v", err)
	}
}

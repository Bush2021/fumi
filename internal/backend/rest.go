package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/oauth2"

	"github.com/Bush2021/fumi/internal/oauth"
)

// REST calls a JSON API with an account's OAuth tokens.
type REST struct {
	HTTP   *http.Client
	Tokens oauth2.TokenSource
	Base   string      // the API's URL, before the paths of the calls
	Header http.Header // sent with every call
}

// HTTPError is a call the API refused.
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body) }

// StatusOf returns the HTTP status of an API's refusal, 0 for other errors.
func StatusOf(err error) int {
	if e, ok := errors.AsType[*HTTPError](err); ok {
		return e.Status
	}
	return 0
}

// Request is a call: body is JSON unless typ says otherwise.
type Request struct {
	Method string
	Path   string // after Base, or a whole URL
	Body   any    // marshaled as JSON, or sent as is when []byte
	Type   string // the body's media type, JSON by default
	Header http.Header
}

// Do makes a call and decodes its JSON answer into out, when not nil. It
// waits and tries again as long as the API says it is throttled, up to a
// few times. A sign-in the provider no longer takes is ErrAuth.
func (c *REST) Do(ctx context.Context, r Request, out any) error {
	resp, err := c.send(ctx, r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		io.Copy(io.Discard, resp.Body)
		return nil
	}
	if b, ok := out.(*[]byte); ok {
		*b, err = io.ReadAll(resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *REST) send(ctx context.Context, r Request) (*http.Response, error) {
	var body []byte
	typ := r.Type
	switch b := r.Body.(type) {
	case nil:
	case []byte:
		body = b
	default:
		var err error
		if body, err = json.Marshal(b); err != nil {
			return nil, err
		}
		typ = "application/json"
	}
	url := r.Path
	if len(url) == 0 || url[0] == '/' {
		url = c.Base + url
	}
	for attempt := 0; ; attempt++ {
		tok, err := c.Tokens.Token()
		if err != nil {
			if errors.Is(err, oauth.ErrRevoked) {
				return nil, fmt.Errorf("%w: %v", ErrAuth, err)
			}
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, r.Method, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		maps.Copy(req.Header, c.Header)
		maps.Copy(req.Header, r.Header)
		if typ != "" {
			req.Header.Set("Content-Type", typ)
		}
		tok.SetAuthHeader(req)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 300 {
			return resp, nil
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		herr := &HTTPError{Status: resp.StatusCode, Body: string(msg)}
		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			// A token the provider gave and no longer takes: signed out.
			return nil, fmt.Errorf("%w: %w: %v", ErrAuth, oauth.ErrRevoked, herr)
		case (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable ||
			resp.StatusCode == http.StatusBadGateway) && attempt < 4:
			wait := time.Duration(1<<attempt) * time.Second
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
				wait = time.Duration(s) * time.Second
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(min(wait, 2*time.Minute)):
			}
			continue
		}
		return nil, herr
	}
}

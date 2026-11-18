package mailout

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"github.com/Bush2021/fumi/internal/config"
)

// ErrAuth is a server's refusal of the user name or the password.
var ErrAuth = errors.New("the server refused the user name or the password")

// Permanent tells an error the server will give again, as a refused
// recipient: sending again does not help until the user changes something.
func Permanent(err error) bool {
	if errors.Is(err, ErrAuth) {
		return true
	}
	var e *smtp.SMTPError
	return errors.As(err, &e) && e.Code >= 500
}

// dial connects to a server, signs in, and hands the client to fn.
func dial(ctx context.Context, s config.Server, username, password string, fn func(*smtp.Client) error) error {
	d := net.Dialer{Timeout: 20 * time.Second}
	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	tlsConfig := &tls.Config{ServerName: s.Host}
	var c *smtp.Client
	switch s.Security {
	case config.StartTLS:
		c, err = smtp.NewClientStartTLS(conn, tlsConfig)
	case config.Plain:
		c = smtp.NewClient(conn)
	default:
		tc := tls.Client(conn, tlsConfig)
		if err = tc.HandshakeContext(ctx); err == nil {
			c = smtp.NewClient(tc)
		}
	}
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if ok, _ := c.Extension("AUTH"); ok {
		var a sasl.Client
		if c.SupportsAuth("PLAIN") {
			a = sasl.NewPlainClient("", username, password)
		} else {
			a = sasl.NewLoginClient(username, password)
		}
		if err := c.Auth(a); err != nil {
			var e *smtp.SMTPError
			if errors.As(err, &e) && (e.Code == 535 || e.Code == 534 || e.Code == 530) {
				return fmt.Errorf("%w: %s", ErrAuth, e.Message)
			}
			return err
		}
	}
	if err := fn(c); err != nil {
		return err
	}
	// The server took the message at the end of DATA. A QUIT that fails
	// after that must not make the outbox send it again.
	c.Quit()
	return nil
}

// Test signs in to a server and out again, to check an account's settings.
func Test(ctx context.Context, s config.Server, username, password string) error {
	return dial(ctx, s, username, password, func(*smtp.Client) error { return nil })
}

// Send submits a message to its recipients.
func Send(ctx context.Context, s config.Server, username, password, from string, rcpt []string, raw []byte) error {
	return dial(ctx, s, username, password, func(c *smtp.Client) error {
		return c.SendMail(from, rcpt, bytes.NewReader(raw))
	})
}

// Package discover finds the IMAP and SMTP servers of an address: from the
// domain's DNS SRV records (RFC 6186, RFC 8314), from Thunderbird's database
// of providers, or at the names servers usually have.
package discover

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Bush2021/fumi/internal/config"
	"github.com/emersion/go-smtp"
)

// ErrNotFound is an address whose server none of the ways found.
var ErrNotFound = errors.New("no server found for the address")

// IMAP finds the IMAP server of an address. client makes the request to
// Thunderbird's database, which tells it the address's domain.
func IMAP(ctx context.Context, email string, client *http.Client) (config.Server, error) {
	domain := config.Domain(email)
	if domain == "" {
		return config.Server{}, ErrNotFound
	}
	var r net.Resolver
	for _, srv := range []struct {
		service  string
		security config.Security
	}{{"imaps", config.TLS}, {"imap", config.StartTLS}} {
		_, addrs, err := r.LookupSRV(ctx, srv.service, "tcp", domain)
		if err == nil && len(addrs) > 0 && addrs[0].Target != "." {
			return config.Server{Host: strings.TrimSuffix(addrs[0].Target, "."), Port: int(addrs[0].Port), Security: srv.security}, nil
		}
	}
	if s, err := ispdb(ctx, domain, client, "imap"); err == nil {
		return s, nil
	}
	for _, host := range []string{"imap." + domain, "mail." + domain, domain} {
		s := config.Server{Host: host, Port: 993, Security: config.TLS}
		if probe(ctx, s, "* OK", "* PREAUTH") {
			return s, nil
		}
	}
	return config.Server{}, ErrNotFound
}

// SMTP finds the server to send the mail of an address through, for an
// account whose IMAP server is imap: a self-hosted server usually takes
// both.
func SMTP(ctx context.Context, email string, imap config.Server, client *http.Client) (config.Server, error) {
	domain := config.Domain(email)
	if domain == "" {
		return config.Server{}, ErrNotFound
	}
	var r net.Resolver
	for _, srv := range []struct {
		service  string
		security config.Security
	}{{"submissions", config.TLS}, {"submission", config.StartTLS}} {
		_, addrs, err := r.LookupSRV(ctx, srv.service, "tcp", domain)
		if err == nil && len(addrs) > 0 && addrs[0].Target != "." {
			return config.Server{Host: strings.TrimSuffix(addrs[0].Target, "."), Port: int(addrs[0].Port), Security: srv.security}, nil
		}
	}
	if s, err := ispdb(ctx, domain, client, "smtp"); err == nil {
		return s, nil
	}
	hosts := []string{"smtp." + domain, "mail." + domain, domain}
	if imap.Host != "" {
		hosts = append([]string{imap.Host}, hosts...)
	}
	for _, host := range hosts {
		for _, s := range []config.Server{{Host: host, Port: 465, Security: config.TLS}, {Host: host, Port: 587, Security: config.StartTLS}} {
			if probe(ctx, s, "220") {
				return s, nil
			}
		}
	}
	return config.Server{}, ErrNotFound
}

// roots verifies the servers' certificates; nil is the system's roots.
var roots *x509.CertPool

// probe tells whether a guessed server speaks TLS with a certificate valid
// for its name and greets with one of greetings. A port that merely
// accepts the connection is not enough: the name may lead to some other
// service, or to the mail server under a name its certificate does not
// cover, and signing in there would fail. A STARTTLS server is taken to be
// SMTP, the only protocol Fumi guesses one for.
func probe(ctx context.Context, s config.Server, greetings ...string) bool {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	d := net.Dialer{Timeout: 4 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", Label(s))
	if err != nil {
		return false
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	cfg := &tls.Config{ServerName: s.Host, RootCAs: roots}
	if s.Security == config.StartTLS {
		c, err := smtp.NewClientStartTLS(conn, cfg)
		if err != nil {
			return false
		}
		c.Close()
		return true
	}
	tc := tls.Client(conn, cfg)
	if err := tc.HandshakeContext(ctx); err != nil {
		return false
	}
	line, err := bufio.NewReader(tc).ReadString('\n')
	if err != nil {
		return false
	}
	for _, g := range greetings {
		if strings.HasPrefix(line, g) {
			return true
		}
	}
	return false
}

type server struct {
	Type       string `xml:"type,attr"`
	Hostname   string `xml:"hostname"`
	Port       int    `xml:"port"`
	SocketType string `xml:"socketType"`
}

type clientConfig struct {
	Incoming []server `xml:"emailProvider>incomingServer"`
	Outgoing []server `xml:"emailProvider>outgoingServer"`
}

// ispdb asks Thunderbird's database for a domain's server of a protocol,
// "imap" or "smtp".
func ispdb(ctx context.Context, domain string, client *http.Client, protocol string) (config.Server, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://autoconfig.thunderbird.net/v1.1/"+domain, nil)
	if err != nil {
		return config.Server{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return config.Server{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return config.Server{}, errors.New(resp.Status)
	}
	var cfg clientConfig
	if err := xml.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		return config.Server{}, err
	}
	for _, s := range append(cfg.Incoming, cfg.Outgoing...) {
		if s.Type != protocol {
			continue
		}
		sec := config.TLS
		if strings.EqualFold(s.SocketType, "STARTTLS") {
			sec = config.StartTLS
		}
		host := strings.ReplaceAll(s.Hostname, "%EMAILDOMAIN%", domain)
		return config.Server{Host: host, Port: s.Port, Security: sec}, nil
	}
	return config.Server{}, ErrNotFound
}

// Label is a server as "host:port".
func Label(s config.Server) string {
	return net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
}

// Package discover finds the IMAP server of an address: from the domain's
// DNS SRV records (RFC 6186), from Thunderbird's database of providers, or
// at the names servers usually have.
package discover

import (
	"context"
	"encoding/xml"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Bush2021/fumi/internal/config"
)

// ErrNotFound is an address whose server none of the ways found.
var ErrNotFound = errors.New("no IMAP server found for the address")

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
	if s, err := ispdb(ctx, domain, client); err == nil {
		return s, nil
	}
	for _, host := range []string{"imap." + domain, "mail." + domain, domain} {
		d := net.Dialer{Timeout: 4 * time.Second}
		if c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, "993")); err == nil {
			c.Close()
			return config.Server{Host: host, Port: 993, Security: config.TLS}, nil
		}
	}
	return config.Server{}, ErrNotFound
}

type clientConfig struct {
	Servers []struct {
		Type       string `xml:"type,attr"`
		Hostname   string `xml:"hostname"`
		Port       int    `xml:"port"`
		SocketType string `xml:"socketType"`
	} `xml:"emailProvider>incomingServer"`
}

func ispdb(ctx context.Context, domain string, client *http.Client) (config.Server, error) {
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
	for _, s := range cfg.Servers {
		if s.Type != "imap" {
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

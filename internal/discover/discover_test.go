package discover

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/Bush2021/fumi/internal/config"
)

// serve accepts TLS connections with a self-signed certificate for names
// and ips, trusted through roots, and greets each with greeting.
func serve(t *testing.T, greeting string, names []string, ips []net.IP) config.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		DNSNames:              names,
		IPAddresses:           ips,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	roots = pool
	t.Cleanup(func() { roots = nil })
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte(greeting + "\r\n"))
			c.Close()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return config.Server{Host: "127.0.0.1", Port: addr.Port, Security: config.TLS}
}

func TestProbe(t *testing.T) {
	local := []net.IP{net.ParseIP("127.0.0.1")}
	for _, tc := range []struct {
		name     string
		greeting string
		names    []string
		ips      []net.IP
		want     bool
	}{
		{"imap", "* OK ready", nil, local, true},
		{"preauth", "* PREAUTH ready", nil, local, true},
		{"certificate for another name", "* OK ready", []string{"*.example.com"}, nil, false},
		{"not imap", "220 smtp ready", nil, local, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := serve(t, tc.greeting, tc.names, tc.ips)
			if got := probe(context.Background(), s, "* OK", "* PREAUTH"); got != tc.want {
				t.Errorf("probe = %v, want %v", got, tc.want)
			}
		})
	}
}

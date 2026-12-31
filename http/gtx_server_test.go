// Copyright 2026 Harness, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package http

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

func gtxFreePort(t *testing.T) int {
	t.Helper()

	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()

	addr, ok := l.Addr().(*net.TCPAddr)
	require.True(t, ok)

	return addr.Port
}

func gtxGet(ctx context.Context, t *testing.T, url string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp.StatusCode, string(body)
}

func TestGtxNewServer_DefaultTimeout(t *testing.T) {
	assert.Equal(t, DefaultReadHeaderTimeout, NewServer(Config{}, nil).config.ReadHeaderTimeout)
	assert.Equal(t, time.Minute, NewServer(Config{ReadHeaderTimeout: time.Minute}, nil).config.ReadHeaderTimeout)
}

func TestGtxServer_ListenAndServe(t *testing.T) {
	ctx := context.Background()
	port := gtxFreePort(t)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "hello %s", r.URL.Path)
	})

	server := NewServer(Config{Host: "127.0.0.1", Port: port}, handler)
	g, shutdown := server.ListenAndServe()

	url := fmt.Sprintf("http://127.0.0.1:%d/gtx", port)

	require.Eventually(t, func() bool {
		status, _ := gtxGet(ctx, t, url)
		return status == http.StatusOK
	}, 5*time.Second, 20*time.Millisecond)

	status, body := gtxGet(ctx, t, url)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "hello /gtx", body)

	shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, shutdown(shutdownCtx))

	require.ErrorIs(t, g.Wait(), http.ErrServerClosed)

	status, _ = gtxGet(ctx, t, url)
	assert.Zero(t, status, "the server doesn't accept connections after the shutdown")
}

func gtxAssertTimeouts(t *testing.T, config Config, servers ...*http.Server) {
	t.Helper()

	for _, srv := range servers {
		assert.Equal(t, config.ReadHeaderTimeout, srv.ReadHeaderTimeout, "server %s", srv.Addr)
		assert.Equal(t, config.IdleTimeout, srv.IdleTimeout, "server %s", srv.Addr)
		assert.NotNil(t, srv.Handler, "server %s", srv.Addr)
	}
}

func TestGtxServer_AllServersUseConfiguredTimeouts(t *testing.T) {
	config := Config{
		Host:              "127.0.0.1",
		Port:              1234,
		ReadHeaderTimeout: 3 * time.Second,
		IdleTimeout:       4 * time.Minute,
	}
	handler := http.NotFoundHandler()

	t.Run("plain", func(t *testing.T) {
		srv := NewServer(config, handler).newHTTPServer("127.0.0.1:1234", handler)

		assert.Equal(t, "127.0.0.1:1234", srv.Addr)
		gtxAssertTimeouts(t, config, srv)
	})

	t.Run("tls", func(t *testing.T) {
		redirectServer, tlsServer := NewServer(config, handler).newTLSServers(false)

		assert.Equal(t, ":http", redirectServer.Addr)
		assert.Equal(t, ":https", tlsServer.Addr)
		assert.Nil(t, tlsServer.TLSConfig)
		gtxAssertTimeouts(t, config, redirectServer, tlsServer)
	})

	t.Run("mtls", func(t *testing.T) {
		caFile := filepath.Join(t.TempDir(), "ca.pem")
		require.NoError(t, os.WriteFile(caFile, []byte("not a certificate"), 0o600))

		mtlsConfig := config
		mtlsConfig.Cert = caFile
		redirectServer, tlsServer := NewServer(mtlsConfig, handler).newTLSServers(true)

		require.NotNil(t, tlsServer.TLSConfig)
		assert.Equal(t, tls.RequireAndVerifyClientCert, tlsServer.TLSConfig.ClientAuth)
		assert.Equal(t, uint16(tls.VersionTLS13), tlsServer.TLSConfig.MinVersion)
		assert.NotNil(t, tlsServer.TLSConfig.ClientCAs)
		gtxAssertTimeouts(t, mtlsConfig, redirectServer, tlsServer)
	})

	t.Run("mtls with a missing CA file panics", func(t *testing.T) {
		mtlsConfig := config
		mtlsConfig.Cert = filepath.Join(t.TempDir(), "missing.pem")

		assert.Panics(t, func() { NewServer(mtlsConfig, handler).newTLSServers(true) })
	})

	t.Run("acme", func(t *testing.T) {
		acmeConfig := config
		acmeConfig.Acme = true
		acmeConfig.AcmeHost = "example.com"
		challengeServer, tlsServer := NewServer(acmeConfig, handler).newAcmeServers()

		assert.Equal(t, ":http", challengeServer.Addr)
		assert.Equal(t, ":https", tlsServer.Addr)
		require.NotNil(t, tlsServer.TLSConfig)
		assert.Equal(t, uint16(tls.VersionTLS12), tlsServer.TLSConfig.MinVersion)
		assert.Equal(t, []string{"h2", "http/1.1"}, tlsServer.TLSConfig.NextProtos)
		assert.NotNil(t, tlsServer.TLSConfig.GetCertificate)
		gtxAssertTimeouts(t, acmeConfig, challengeServer, tlsServer)
	})
}

// gtxSelfSignedCert writes a self-signed certificate for 127.0.0.1 into a temp dir
// and returns the certificate file, the key file and the parsed certificate.
func gtxSelfSignedCert(t *testing.T) (string, string, tls.Certificate) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "gtx-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	return certFile, keyFile, pair
}

// gtxStartTLSServer starts a server with the redirect and HTTPS servers on free ports.
func gtxStartTLSServer(
	t *testing.T,
	config Config,
	start func(*Server) (*errgroup.Group, ShutdownFunction),
) (string, string) {
	t.Helper()

	httpPort, httpsPort := gtxFreePort(t), gtxFreePort(t)
	server := NewServer(config, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "secure %s", r.URL.Path)
	}))
	server.httpAddr = fmt.Sprintf("127.0.0.1:%d", httpPort)
	server.httpsAddr = fmt.Sprintf("127.0.0.1:%d", httpsPort)

	g, shutdown := start(server)
	t.Cleanup(func() {
		require.NoError(t, shutdown(context.Background()))
		require.ErrorIs(t, g.Wait(), http.ErrServerClosed)
	})

	return server.httpAddr, server.httpsAddr
}

func gtxRequest(ctx context.Context, t *testing.T, client *http.Client, url string) (*http.Response, error) {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)

	return client.Do(req) //nolint:bodyclose // the caller closes the body.
}

func gtxClient(cert *tls.Certificate, roots *x509.CertPool) *http.Client {
	tlsConfig := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	if cert != nil {
		tlsConfig.Certificates = []tls.Certificate{*cert}
	}

	return &http.Client{
		Transport: &http.Transport{TLSClientConfig: tlsConfig, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func TestGtxServer_ListenAndServeTLS(t *testing.T) {
	ctx := context.Background()
	certFile, keyFile, pair := gtxSelfSignedCert(t)
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(leaf)

	httpAddr, httpsAddr := gtxStartTLSServer(
		t,
		Config{Cert: certFile, Key: keyFile, IdleTimeout: time.Minute},
		func(s *Server) (*errgroup.Group, ShutdownFunction) { return s.ListenAndServe() },
	)
	client := gtxClient(nil, roots)

	require.Eventually(t, func() bool {
		resp, err := gtxRequest(ctx, t, client, "https://"+httpsAddr+"/gtx")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, 5*time.Second, 20*time.Millisecond)

	resp, err := gtxRequest(ctx, t, client, "https://"+httpsAddr+"/gtx")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, "secure /gtx", string(body))

	resp, err = gtxRequest(ctx, t, client, "http://"+httpAddr+"/a/b")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.Equal(t, "https://"+httpAddr+"/a/b", resp.Header.Get("Location"))
}

func TestGtxServer_ListenAndServeMTLS(t *testing.T) {
	ctx := context.Background()
	certFile, keyFile, pair := gtxSelfSignedCert(t)
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(leaf)

	_, httpsAddr := gtxStartTLSServer(
		t,
		Config{Cert: certFile, Key: keyFile, IdleTimeout: time.Minute},
		func(s *Server) (*errgroup.Group, ShutdownFunction) { return s.ListenAndServeMTLS() },
	)

	withCert := gtxClient(&pair, roots)
	require.Eventually(t, func() bool {
		resp, reqErr := gtxRequest(ctx, t, withCert, "https://"+httpsAddr+"/gtx")
		if reqErr != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, 5*time.Second, 20*time.Millisecond)

	resp, err := gtxRequest(ctx, t, gtxClient(nil, roots), "https://"+httpsAddr+"/gtx")
	if err == nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err, "a client without a certificate is rejected")
}

func TestGtxServer_ListenAndServeAcme(t *testing.T) {
	ctx := context.Background()

	httpAddr, httpsAddr := gtxStartTLSServer(
		t,
		Config{Acme: true, AcmeHost: "example.com", IdleTimeout: time.Minute},
		func(s *Server) (*errgroup.Group, ShutdownFunction) { return s.ListenAndServe() },
	)
	client := gtxClient(nil, nil)

	// The challenge server sends everything except ACME challenges to https.
	require.Eventually(t, func() bool {
		resp, err := gtxRequest(ctx, t, client, "http://"+httpAddr+"/gtx")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusFound
	}, 5*time.Second, 20*time.Millisecond)

	// The HTTPS server is listening, it only can't serve a certificate for 127.0.0.1.
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", httpsAddr)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}

func TestGtxServer_ClosesIdleConnections(t *testing.T) {
	ctx := context.Background()
	port := gtxFreePort(t)

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "ok")
	})

	server := NewServer(Config{Host: "127.0.0.1", Port: port, IdleTimeout: 200 * time.Millisecond}, handler)
	g, shutdown := server.ListenAndServe()
	defer func() {
		require.NoError(t, shutdown(ctx))
		require.ErrorIs(t, g.Wait(), http.ErrServerClosed)
	}()

	addr := fmt.Sprintf("127.0.0.1:%d", port)

	var conn net.Conn
	require.Eventually(t, func() bool {
		var err error
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	defer func() { _ = conn.Close() }()

	_, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\n\r\n", addr)
	require.NoError(t, err)

	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.False(t, resp.Close, "the connection is kept alive after the request")

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, io.EOF, "the server closes the connection once it has been idle for IdleTimeout")
}

func TestGtxServer_ListenAndServeFailsIfPortIsTaken(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()

	addr, ok := l.Addr().(*net.TCPAddr)
	require.True(t, ok)

	g, shutdown := NewServer(Config{Host: "127.0.0.1", Port: addr.Port}, http.NotFoundHandler()).ListenAndServe()

	err = g.Wait()
	require.Error(t, err)
	assert.False(t, errors.Is(err, http.ErrServerClosed))

	require.NoError(t, shutdown(context.Background()))
}

func TestGtxRedirect(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{name: "root", url: "http://example.com/", want: "https://example.com/"},
		{name: "path", url: "http://example.com/a/b", want: "https://example.com/a/b"},
		{name: "empty path", url: "http://example.com", want: "https://example.com/"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			redirect(rec, httptest.NewRequest(http.MethodGet, test.url, nil))

			assert.Equal(t, http.StatusTemporaryRedirect, rec.Code)
			assert.Equal(t, test.want, rec.Header().Get("Location"))
		})
	}
}

func TestGtxNoOpListenAndServeServer(t *testing.T) {
	var s ListenAndServeServer = NoOpListenAndServeServer{}

	g, shutdown := s.ListenAndServe()
	require.NotNil(t, g)
	require.NoError(t, g.Wait())
	require.NoError(t, shutdown(context.Background()))
}

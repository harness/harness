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

package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"
	"time"

	"github.com/harness/gitness/app/api/controller/repo"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
)

func TestDefaultKeyExchanges(t *testing.T) {
	s := &Server{RepoCtrl: &repo.Controller{}}
	require.NoError(t, s.sanitize())

	require.NotEmpty(t, s.KeyExchanges)
	assert.Equal(t, gossh.KeyExchangeMLKEM768X25519, s.KeyExchanges[0],
		"the post-quantum hybrid should be preferred")
	assert.Contains(t, s.KeyExchanges, "curve25519-sha256",
		"classical key exchanges must still be offered to older clients")

	assert.Contains(t, gossh.SupportedAlgorithms().KeyExchanges, gossh.KeyExchangeMLKEM768X25519,
		"the pinned x/crypto must implement the post-quantum hybrid")
}

func TestConfiguredKeyExchangesOverrideDefaults(t *testing.T) {
	s := &Server{RepoCtrl: &repo.Controller{}, KeyExchanges: []string{"curve25519-sha256"}}
	require.NoError(t, s.sanitize())

	assert.Equal(t, []string{"curve25519-sha256"}, s.KeyExchanges)
}

func TestPostQuantumKeyExchangeHandshake(t *testing.T) {
	s := &Server{RepoCtrl: &repo.Controller{}}
	require.NoError(t, s.sanitize())

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := gossh.NewSignerFromKey(priv)
	require.NoError(t, err)

	serverCfg := &gossh.ServerConfig{NoClientAuth: true}
	serverCfg.AddHostKey(signer)
	serverCfg.KeyExchanges = s.KeyExchanges

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		c, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer c.Close()
		conn, chans, reqs, serr := gossh.NewServerConn(c, serverCfg)
		if serr != nil {
			return
		}
		go gossh.DiscardRequests(reqs)
		go func() {
			for range chans {
			}
		}()
		_ = conn.Wait()
	}()

	clientCfg := &gossh.ClientConfig{
		User:            "u",
		HostKeyCallback: gossh.FixedHostKey(signer.PublicKey()),
		Timeout:         10 * time.Second,
		Config:          gossh.Config{KeyExchanges: []string{gossh.KeyExchangeMLKEM768X25519}},
	}
	cc, err := gossh.Dial("tcp", ln.Addr().String(), clientCfg)
	require.NoError(t, err)
	require.NoError(t, cc.Close())
	<-done
}

// Copyright 2022 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"cloud.google.com/go/cloudsqlconn"
	"github.com/GoogleCloudPlatform/cloud-sql-proxy/v2/internal/log"
	"github.com/google/go-cmp/cmp"
)

func TestClientUsesSyncAtomicAlignment(t *testing.T) {
	// The sync/atomic pkg has a bug that requires the developer to guarantee
	// 64-bit alignment when using 64-bit functions on 32-bit systems.
	c := &Client{} //nolint:staticcheck

	if a := unsafe.Offsetof(c.connCount); a%64 != 0 {
		t.Errorf("Client.connCount is not 64-bit aligned: want 0, got %v", a)
	}
}

func TestParseImpersonationChain(t *testing.T) {
	tcs := []struct {
		desc       string
		in         string
		wantTarget string
		wantChain  []string
	}{
		{
			desc:       "when there is only a target",
			in:         "sv1@developer.gserviceaccount.com",
			wantTarget: "sv1@developer.gserviceaccount.com",
		},
		{
			desc:       "when there are delegates",
			in:         "sv1@developer.gserviceaccount.com,sv2@developer.gserviceaccount.com,sv3@developer.gserviceaccount.com",
			wantTarget: "sv1@developer.gserviceaccount.com",
			wantChain: []string{
				"sv3@developer.gserviceaccount.com",
				"sv2@developer.gserviceaccount.com",
			},
		},
	}
	for _, tc := range tcs {
		t.Run(tc.desc, func(t *testing.T) {
			gotTarget, gotChain := parseImpersonationChain(tc.in)
			if gotTarget != tc.wantTarget {
				t.Fatalf("target: want = %v, got = %v", tc.wantTarget, gotTarget)
			}
			if !equalSlice(tc.wantChain, gotChain) {
				t.Fatalf("want chain != got chain: %v", cmp.Diff(tc.wantChain, gotChain))
			}
		})
	}
}

func equalSlice[T comparable](x, y []T) bool {
	if len(x) != len(y) {
		return false
	}
	for i := 0; i < len(x); i++ {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// acceptResult is what a fakeListener returns from one call to Accept.
type acceptResult struct {
	conn net.Conn
	err  error
}

type fakeListener struct {
	net.Listener
	results chan acceptResult
}

func (l *fakeListener) Accept() (net.Conn, error) {
	r := <-l.results
	return r.conn, r.err
}

type signalDialer struct {
	dialed chan struct{}
}

func (d *signalDialer) Dial(context.Context, string, ...cloudsqlconn.DialOption) (net.Conn, error) {
	d.dialed <- struct{}{}
	return nil, errors.New("no backend")
}

func (*signalDialer) EngineVersion(context.Context, string) (string, error) {
	return "", nil
}

func (*signalDialer) Close() error { return nil }

func TestServeSocketMountSurvivesFileDescriptorLimit(t *testing.T) {
	acceptErr := func(err error) acceptResult {
		return acceptResult{err: &net.OpError{
			Op: "accept", Net: "tcp", Err: os.NewSyscallError("accept4", err),
		}}
	}
	l := &fakeListener{results: make(chan acceptResult, 4)}
	d := &signalDialer{dialed: make(chan struct{}, 1)}
	c := &Client{conf: &Config{}, dialer: d, logger: log.NewStdLogger(io.Discard, io.Discard)}

	served := make(chan error, 1)
	go func() {
		served <- c.serveSocketMount(context.Background(), &socketMount{inst: "proj:region:inst", listener: l})
	}()

	client, server := net.Pipe()
	defer client.Close()
	l.results <- acceptErr(syscall.EMFILE)
	l.results <- acceptErr(syscall.ENFILE)
	l.results <- acceptResult{conn: server}

	select {
	case <-d.dialed:
	case err := <-served:
		t.Fatalf("stopped serving after a temporary accept error: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the connection to be served")
	}

	// An error that can't resolve itself still ends the accept loop.
	l.results <- acceptErr(net.ErrClosed)
	select {
	case err := <-served:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("want = %v, got = %v", net.ErrClosed, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for serveSocketMount to return")
	}
}

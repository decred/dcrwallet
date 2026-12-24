// Copyright (c) 2013-2014 The btcsuite developers
// Copyright (c) 2015 The Decred developers
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package jsonrpc

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/decred/dcrd/chaincfg/v3"
	"github.com/gorilla/websocket"
)

func TestThrottle(t *testing.T) {
	const threshold = 1
	busy := make(chan struct{})

	srv := httptest.NewServer(throttledFn(threshold,
		func(w http.ResponseWriter, r *http.Request) {
			<-busy
		}),
	)

	type resp struct {
		resp *http.Response
		err  error
	}
	responses := make(chan resp, 2)
	for i := 0; i < cap(responses); i++ {
		go func() {
			r, err := http.Get(srv.URL)
			responses <- resp{r, err}
		}()
	}

	got := make(map[int]int, cap(responses))
	for i := 0; i < cap(responses); i++ {
		r := <-responses
		if r.err != nil {
			t.Fatal(r.err)
		}
		got[r.resp.StatusCode]++

		if i == 0 {
			close(busy)
		}
	}

	want := map[int]int{200: 1, 429: 1}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("status codes: want: %v, got: %v", want, got)
	}
}

// TestWebsocketReadLimit ensures websocket messages up to the maximum request
// size are handled and that larger messages disconnect the client.
func TestWebsocketReadLimit(t *testing.T) {
	const user, pass = "user", "pass"

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	opts := &Options{
		Username:            user,
		Password:            pass,
		MaxPOSTClients:      1,
		MaxWebsocketClients: 2,
	}
	srv := NewServer(t.Context(), opts, chaincfg.SimNetParams(), nil,
		[]net.Listener{lis})
	defer srv.Stop()

	tests := []struct {
		name    string
		size    int
		wantErr bool
	}{
		{"at limit", maxRequestSize, false},
		{"over limit", maxRequestSize + 1, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			header := http.Header{}
			header.Set("Authorization", string(httpBasicAuth(user, pass)))
			url := "ws://" + lis.Addr().String() + "/ws"
			conn, _, err := websocket.DefaultDialer.Dial(url, header)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			err = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			if err != nil {
				t.Fatal(err)
			}

			// The message is not valid JSON, so the server responds with an
			// error without requiring a wallet when the message is read.
			msg := bytes.Repeat([]byte{' '}, test.size)
			err = conn.WriteMessage(websocket.TextMessage, msg)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = conn.ReadMessage()
			if !test.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
				t.Fatalf("got error %v, want close code %d", err,
					websocket.CloseMessageTooBig)
			}

			// The server must also close the underlying connection.
			_, err = conn.NetConn().Read(make([]byte, 1))
			var netErr net.Error
			if err == nil || errors.As(err, &netErr) && netErr.Timeout() {
				t.Fatalf("connection was not closed by the server: %v", err)
			}
		})
	}
}

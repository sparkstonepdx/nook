package ws

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test") != "yes" {
			http.Error(w, "no header", 401)
			return
		}
		c, err := Accept(w, r)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			m, err := c.ReadText()
			if err != nil {
				return
			}
			c.WriteText(append([]byte("echo:"), m...))
		}
	}))
	defer srv.Close()
	conf := srv.Client().Transport.(*http.Transport).TLSClientConfig

	if _, err := Dial(srv.URL, nil, conf); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("no header: %v", err)
	}
	c, err := Dial(srv.URL, http.Header{"X-Test": {"yes"}}, conf)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, m := range [][]byte{[]byte("hi"), bytes.Repeat([]byte("x"), 300), bytes.Repeat([]byte("y"), 70000)} {
		c.Ping()
		if err := c.WriteText(m); err != nil {
			t.Fatal(err)
		}
		got, err := c.ReadText()
		if err != nil || string(got) != "echo:"+string(m) {
			t.Fatalf("%d bytes: got %d %v", len(m), len(got), err)
		}
	}
}

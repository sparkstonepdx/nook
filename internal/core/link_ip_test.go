package core

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A server reached at its IP: the code names its certificate authority, which is fetched, checked against the
// code, and then the only one trusted there.
func TestJoinAtIP(t *testing.T) {
	me := linkTest(t)
	var ca, served string
	var answerCA *string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/link/ca":
			io.WriteString(w, served)
		case "/api/v1/link/hello":
			json.NewEncoder(w).Encode(LinkSelf{ID: "beta-4d5e6f", Name: "203.0.113.7:8443", URL: "https://203.0.113.7:8443", Pub: me.Pub, CA: *answerCA, Kind: LinkSame})
		}
	}))
	defer srv.Close()
	ca = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	sum, err := caSum(ca)
	if err != nil {
		t.Fatal(err)
	}
	linkBase = func(string) string { return srv.URL }
	linkInsecure = srv.Client()
	t.Cleanup(func() { linkInsecure = nil })
	h := New(io.Discard)
	code := "nooklink_203.0.113.7:8443/" + strings.Repeat("a", 43)

	// someone else answering at the IP, with another certificate authority
	served, answerCA = strings.Replace(ca, "MII", "MIJ", 1), &ca
	if _, err := h.LinkJoin(code+"/"+sum, ""); err == nil {
		t.Fatal("a certificate authority that isn't the code's was taken")
	}
	// the right one, but the hello names another
	other := ""
	served, answerCA = ca, &other
	if _, err := h.LinkJoin(code+"/"+sum, ""); err == nil || !strings.Contains(err.Error(), "different certificate authority") {
		t.Fatalf("hello's CA: %v", err)
	}
	// without the code's fingerprint, the default client doesn't trust the server's certificate
	answerCA = &ca
	if _, err := h.LinkJoin(code, ""); err == nil {
		t.Fatal("joined an IP without trusting its certificate authority")
	}
	l, err := h.LinkJoin(code+"/"+sum, "")
	if err != nil || l.CA != ca || l.Name != "203.0.113.7:8443" {
		t.Fatalf("%+v %v", l, err)
	}
	// and later requests there trust it, pinned
	if _, err := LinkSend(l.ID, "POST", "/api/v1/link/rpc", []byte("{}")); err != nil {
		t.Fatalf("pinned send: %v", err)
	}
}

func TestLinkCodeAtIP(t *testing.T) {
	linkTest(t)
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	srv.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	base := linkSelf
	linkSelf = func() (LinkSelf, error) {
		s, err := base()
		s.Name, s.URL, s.CA = "203.0.113.9:8443", "https://203.0.113.9:8443", ca
		return s, err
	}
	code, err := New(io.Discard).LinkCode(LinkSame, "", MadeOnServer)
	if err != nil {
		t.Fatal(err)
	}
	sum, _ := caSum(ca)
	m := linkRE.FindStringSubmatch(code)
	if m == nil || m[1] != "203.0.113.9:8443" || m[3] != sum {
		t.Fatalf("code %q", code)
	}
}

// A linked server moving to a domain announces it; who it is can't change that way.
func TestLinkUpdate(t *testing.T) {
	me := linkTest(t)
	saveLink(Link{ID: me.ID, Name: "203.0.113.7:8443", URL: "https://203.0.113.7:8443", Pub: me.Pub, CA: "x", Kind: LinkSame})
	var got error
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, got = LinkUpdate(LinkSigned{From: r.Header.Get("Nook-Link"), Time: r.Header.Get("Nook-Time"), Signature: r.Header.Get("Nook-Signature"), Method: r.Method, Path: r.URL.Path, Body: body})
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	linkBase = func(string) string { return srv.URL }
	linkClient = srv.Client()
	oldHTTP := linkHTTP
	linkHTTP = func(string) *http.Client { return srv.Client() }
	t.Cleanup(func() { linkHTTP = oldHTTP })

	evil, _ := json.Marshal(LinkSelf{ID: me.ID, Name: "admin.alpha.example", URL: "https://admin.alpha.example", Pub: strings.Repeat("A", 43) + "="})
	LinkSend(me.ID, "POST", "/api/v1/link/update", evil)
	if got == nil {
		t.Fatal("a new key was taken")
	}
	b, _ := json.Marshal(me) // admin.alpha.example, no CA
	LinkSend(me.ID, "POST", "/api/v1/link/update", b)
	l, _ := FindLink(me.ID)
	if got != nil || l.Name != "admin.alpha.example" || l.CA != "" {
		t.Fatalf("%+v %v", l, got)
	}
}

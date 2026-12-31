package web

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestServeUI(t *testing.T) {
	const script = "console.log('nook')"
	s := &Server{UI: fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html>")},
		"assets/index-aaaa.js": {Data: []byte(script)},
		"assets/inter.woff2":   {Data: []byte("font")},
	}}
	get := func(path, accept string) *http.Response {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept-Encoding", accept)
		w := httptest.NewRecorder()
		s.serveUI(w, r)
		return w.Result()
	}
	for range 2 { // compressed, then kept
		res := get("/assets/index-aaaa.js", "br;q=1.0, gzip")
		if res.Header.Get("Content-Encoding") != "gzip" || res.Header.Get("Vary") != "Accept-Encoding" || res.Header.Get("Content-Type") != "text/javascript" {
			t.Fatalf("headers: %v", res.Header)
		}
		unzipped, err := gzip.NewReader(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(unzipped); string(b) != script {
			t.Fatalf("got %q", b)
		}
	}
	for _, accept := range []string{"", "br", "gzip;q=0", "gzip; q=0.0"} {
		res := get("/assets/index-aaaa.js", accept)
		if b, _ := io.ReadAll(res.Body); string(b) != script || res.Header.Get("Content-Encoding") != "" {
			t.Errorf("Accept-Encoding %q: %q %v", accept, b, res.Header)
		}
	}
	if res := get("/assets/inter.woff2", "gzip"); res.Header.Get("Content-Encoding") != "" {
		t.Error("a font is compressed already")
	}
	if res := get("/apps/fern", "gzip"); res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("a page's address: %d %v", res.StatusCode, res.Header)
	}
	// an older build's file: not the page, which a tab would take for the script and a cache would keep
	if res := get("/assets/index-bbbb.js", "gzip"); res.StatusCode != 404 || res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("a file that's gone: %d %v", res.StatusCode, res.Header)
	}
}

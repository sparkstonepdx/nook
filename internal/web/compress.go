package web

// The dashboard's scripts and styles, sent compressed: nook-web answers for them itself, and Caddy passes them on as
// they are.

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// zippedAssets compresses each file once, the first time it's asked for. A file under assets/ is named by its
// content, so what's kept for a name never goes out of date.
type zippedAssets struct {
	mu     sync.Mutex
	byName map[string][]byte
}

func (z *zippedAssets) of(name string, data []byte) []byte {
	z.mu.Lock()
	defer z.mu.Unlock()
	if kept, ok := z.byName[name]; ok {
		return kept
	}
	var out bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
	writer.Write(data)
	writer.Close()
	if z.byName == nil {
		z.byName = map[string][]byte{}
	}
	z.byName[name] = out.Bytes()
	return out.Bytes()
}

func acceptsGzip(r *http.Request) bool {
	for _, offer := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(offer), ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		quality, given := strings.CutPrefix(strings.ReplaceAll(params, " ", ""), "q=")
		value, err := strconv.ParseFloat(quality, 64)
		return !given || (err == nil && value > 0)
	}
	return false
}

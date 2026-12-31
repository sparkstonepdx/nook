// Package ws is the part of WebSocket (RFC 6455) nook uses: text messages, ping and pong, close. A server side
// for the dashboard's browser tabs and linked servers, and a client side for linking, with no dependencies.
package ws

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	opText  = 1
	opClose = 8
	opPing  = 9
	opPong  = 10

	// MaxMessage is the largest message either side takes.
	MaxMessage = 4 << 20
)

var ErrClosed = errors.New("websocket closed")

type Conn struct {
	c      net.Conn
	r      *bufio.Reader
	client bool // a client masks what it sends
	wmu    sync.Mutex
	closed atomic.Bool
}

func accept(key string) string {
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h[:])
}

// IsUpgrade says whether r asks for a WebSocket.
func IsUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

// Accept upgrades the request. The caller has already checked who's asking (and the Origin, for a browser).
func Accept(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if r.Method != "GET" || !IsUpgrade(r) || key == "" || r.Header.Get("Sec-WebSocket-Version") != "13" {
		http.Error(w, "expected a websocket", 400)
		return nil, errors.New("not a websocket request")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("can't take over the connection")
	}
	c, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Time{}) // the http.Server's read and write timeouts don't apply any more
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept(key))
	if err := rw.Flush(); err != nil {
		c.Close()
		return nil, err
	}
	return &Conn{c: c, r: rw.Reader}, nil
}

// Dial opens a WebSocket to rawURL (https:// or http://), sending header with the handshake.
func Dial(rawURL string, header http.Header, tlsConf *tls.Config) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if u.Port() == "" {
		host += map[string]string{"https": ":443", "http": ":80"}[u.Scheme]
	}
	d := &net.Dialer{Timeout: 15 * time.Second}
	var c net.Conn
	if u.Scheme == "https" {
		conf := &tls.Config{ServerName: u.Hostname()}
		if tlsConf != nil {
			conf = tlsConf.Clone()
			if conf.ServerName == "" {
				conf.ServerName = u.Hostname()
			}
		}
		conf.NextProtos = []string{"http/1.1"}
		c, err = tls.DialWithDialer(d, "tcp", host, conf)
	} else {
		c, err = d.Dial("tcp", host)
	}
	if err != nil {
		return nil, err
	}
	b := make([]byte, 16)
	rand.Read(b)
	key := base64.StdEncoding.EncodeToString(b)
	req := &http.Request{Method: "GET", URL: u, Host: u.Host, Header: http.Header{}, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", key)
	req.Header.Set("Sec-WebSocket-Version", "13")
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if err := req.Write(c); err != nil {
		c.Close()
		return nil, err
	}
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		c.Close()
		return nil, err
	}
	if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != accept(key) {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		c.Close()
		return nil, &HandshakeError{Status: resp.StatusCode, Body: string(body)}
	}
	c.SetDeadline(time.Time{})
	return &Conn{c: c, r: r, client: true}, nil
}

// HandshakeError is a server that answered the upgrade with something else.
type HandshakeError struct {
	Status int
	Body   string
}

func (e *HandshakeError) Error() string {
	return fmt.Sprintf("the server answered %d: %s", e.Status, strings.TrimSpace(e.Body))
}

func (c *Conn) writeFrame(op byte, p []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed.Load() {
		return ErrClosed
	}
	h := []byte{0x80 | op}
	mask := byte(0)
	if c.client {
		mask = 0x80
	}
	switch n := len(p); {
	case n < 126:
		h = append(h, mask|byte(n))
	case n <= 0xffff:
		h = append(h, mask|126, byte(n>>8), byte(n))
	default:
		h = binary.BigEndian.AppendUint64(append(h, mask|127), uint64(n))
	}
	if c.client {
		k := make([]byte, 4)
		rand.Read(k)
		h = append(h, k...)
		m := make([]byte, len(p))
		for i := range p {
			m[i] = p[i] ^ k[i%4]
		}
		p = m
	}
	c.c.SetWriteDeadline(time.Now().Add(30 * time.Second))
	if _, err := c.c.Write(append(h, p...)); err != nil {
		return err
	}
	return nil
}

// WriteText sends one text message. Safe from several goroutines.
func (c *Conn) WriteText(p []byte) error { return c.writeFrame(opText, p) }

// Ping sends a ping; the other side's pong is taken by ReadText.
func (c *Conn) Ping() error { return c.writeFrame(opPing, nil) }

// ReadText is the next text message, answering pings and skipping pongs on the way. One reader at a time.
func (c *Conn) ReadText() ([]byte, error) {
	var msg []byte
	for {
		var h [2]byte
		if _, err := io.ReadFull(c.r, h[:]); err != nil {
			return nil, err
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		masked, n := h[1]&0x80 != 0, uint64(h[1]&0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		if n > MaxMessage || uint64(len(msg))+n > MaxMessage {
			c.Close()
			return nil, errors.New("websocket message too big")
		}
		if masked == c.client { // clients mask, servers don't
			c.Close()
			return nil, errors.New("websocket frame masked the wrong way")
		}
		var k [4]byte
		if masked {
			if _, err := io.ReadFull(c.r, k[:]); err != nil {
				return nil, err
			}
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(c.r, p); err != nil {
			return nil, err
		}
		if masked {
			for i := range p {
				p[i] ^= k[i%4]
			}
		}
		switch op {
		case opPing:
			c.writeFrame(opPong, p)
		case opPong:
		case opClose:
			c.writeFrame(opClose, nil)
			c.Close()
			return nil, ErrClosed
		case opText, 0:
			msg = append(msg, p...)
			if fin {
				return msg, nil
			}
		default:
			c.Close()
			return nil, fmt.Errorf("websocket opcode %d not handled", op)
		}
	}
}

// Close ends the connection at once, a message half sent to a side that isn't reading included.
func (c *Conn) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	return c.c.Close()
}

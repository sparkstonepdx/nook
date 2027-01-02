package core

// Linked servers (#111, step B). Two nook servers that trust each other: each has an Ed25519 key, and each keeps
// the other's public key. A dashboard then acts on a linked server by sending it signed requests, which it runs
// through its own helper as if a local admin had clicked.
//
//	1. code   the server to be linked makes a one-time code: its dashboard's address and a secret, 24 hours
//	2. join   the other server sends its id, address and public key to /api/v1/link/hello with the secret as a
//	          bearer token, and gets back the same about the first. Both now hold a Link to the other.
//	3. use    signed requests to /api/v1/link/*: who sent it, to whom, the method, path, time and the body's
//	          sha256, signed with the sender's key. The receiver checks the signature against the link, the
//	          time against its clock (5 minutes either way) and that it hasn't seen the signature before.
//	4. end    either side removes the link, and tells the other (best effort): a link one side has dropped
//	          is refused there either way.
//
// The private key never leaves the helper (root): the dashboard asks it to send, and to check what arrives.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/sparkstonepdx/nook/internal/token"
	"github.com/sparkstonepdx/nook/internal/ws"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

const (
	LinkSame    = "same"    // both servers are yours: everything, and users kept in step
	LinkManaged = "managed" // a code's kind: this server is to be managed by the one that takes it
	LinkManager = "manager" // on a managed server: the server that manages it, with its Role
	LinkClient  = "client"  // on the managing server: a server it manages, in its Entity

	RoleOperator = "operator" // deploys, store, env, domains, updates, logs
	RoleAdmin    = "admin"    // everything a local admin does, but backups' settings

	linkTTL  = 24 * time.Hour
	linkSkew = 5 * time.Minute
)

var (
	linkDir   = "/etc/nook/link" // key, codes (a var for tests)
	linksFile = "/etc/nook/links.json"
	// nooklink_ADDRESS/SECRET, or for a server reached at its IP, nooklink_IP:PORT/SECRET/CA: its certificate
	// authority's sha256, so the other server trusts that one and nothing else there
	linkRE = regexp.MustCompile(`^nooklink_([A-Za-z0-9.-]+(?::[0-9]{1,5})?)/([A-Za-z0-9_-]{43})(?:/([A-Za-z0-9_-]{43}))?$`)
	// caddyCA is the root of Caddy's own certificate authority, which signs the dashboard's certificate at the IP
	caddyCA  = "/var/lib/caddy/.local/share/caddy/pki/authorities/local/root.crt"
	linkIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	linkHost = regexp.MustCompile(`^[A-Za-z0-9.-]+(?::[0-9]{1,5})?$`)
	linkMu   sync.Mutex // links.json, codes.json and linkHolds; links.json also has a lock file (lockLinks)
)

// Link is a server this one is linked to.
type Link struct {
	ID     string `json:"id"`               // its server id
	Name   string `json:"name"`             // its dashboard's address
	URL    string `json:"url"`              // https://NAME
	Pub    string `json:"pub"`              // its Ed25519 public key, base64
	CA     string `json:"ca,omitempty"`     // reached at its IP: the certificate authority (PEM) trusted there, alone
	Kind   string `json:"kind"`             // LinkSame, LinkManager or LinkClient
	Role   string `json:"role,omitempty"`   // a managed link's: RoleOperator or RoleAdmin
	Entity string `json:"entity,omitempty"` // on the managing side: which client the server belongs to
	Since  int64  `json:"since"`
	Seen   int64  `json:"seen,omitempty"` // the last request it sent that checked out
	Told   string `json:"told,omitempty"` // this server's address, as it last took it (addressMark)
}

// LinkSelf is what this server tells another about itself.
type LinkSelf struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
	Pub  string `json:"pub"`
	CA   string `json:"ca,omitempty"`   // reached at its IP: its certificate authority (PEM)
	Kind string `json:"kind,omitempty"` // in a hello's answer: what the link is (LinkSame or LinkManaged)
	Role string `json:"role,omitempty"` // and a managed link's role
}

func writeLinks(l []Link) error {
	if l == nil {
		l = []Link{}
	}
	b, _ := json.MarshalIndent(l, "", "  ")
	return config.WriteAtomic(linksFile, b, 0o600)
}

// Links is every server this one is linked to.
func Links() []Link {
	links, err := readLinksFile()
	if err != nil {
		log.Printf("links: %v", err)
	}
	return links
}

// FindLink is the link to server id.
func FindLink(id string) (Link, bool) {
	for _, l := range Links() {
		if l.ID == id {
			return l, true
		}
	}
	return Link{}, false
}

// saveLink makes a link, in place of any there was with the same server.
func saveLink(l Link) error {
	if _, _, err := moveLink(l.ID, linkEvent{name: linkMade, link: l}); err != nil {
		return err
	}
	linksChanged() // what was open under an earlier link with it ends; without a helper, nothing is
	return nil
}

// linkKey is this server's signing key, made on first use.
func linkKey() (ed25519.PrivateKey, error) {
	p := filepath.Join(linkDir, "key")
	if b, err := os.ReadFile(p); err == nil {
		seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err == nil && len(seed) == ed25519.SeedSize {
			return ed25519.NewKeyFromSeed(seed), nil
		}
		return nil, fmt.Errorf("%s isn't a key: remove it to make a new one (every link will need making again)", p)
	}
	seed := make([]byte, ed25519.SeedSize)
	rand.Read(seed)
	os.MkdirAll(linkDir, 0o700)
	if err := config.WriteAtomic(p, []byte(hex.EncodeToString(seed)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// linkSelf is this server: its id, address and public key. Its address is the dashboard's, or without one, its IP
// and port, with the certificate authority that signs the certificate there.
var linkSelf = func() (LinkSelf, error) {
	d := config.LoadDashboard()
	k, err := linkKey()
	if err != nil {
		return LinkSelf{}, err
	}
	pub := base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey))
	if d.Host != "" {
		return LinkSelf{ID: serverID(), Name: d.Host, URL: "https://" + d.Host, Pub: pub}, nil
	}
	host := config.Load().SSHHost
	if !d.IPAccess || host == "" || net.ParseIP(host) == nil || net.ParseIP(host).To4() == nil {
		return LinkSelf{}, errors.New("set the dashboard's address first (Domains page), or turn its IP address on: linked servers reach each other there")
	}
	ca, err := os.ReadFile(caddyCA)
	if err != nil {
		return LinkSelf{}, fmt.Errorf("the certificate at %s:%s isn't made yet: open https://%s:%s once, then try again", host, d.IPPort, host, d.IPPort)
	}
	name := host + ":" + d.IPPort
	return LinkSelf{ID: serverID(), Name: name, URL: "https://" + name, Pub: pub, CA: string(ca)}, nil
}

// caSum is a certificate authority's fingerprint, as a link code carries it.
func caSum(pemText string) (string, error) {
	b, _ := pem.Decode([]byte(pemText))
	if b == nil || b.Type != "CERTIFICATE" {
		return "", errors.New("that isn't a certificate")
	}
	if _, err := x509.ParseCertificate(b.Bytes); err != nil {
		return "", err
	}
	sum := sha256.Sum256(b.Bytes)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// linkHTTP is the client for a server: one that trusts only its certificate authority when it has one.
var linkHTTP = func(ca string) *http.Client {
	if ca == "" {
		return linkClient
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(ca))
	return &http.Client{Timeout: 15 * time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
}

func (s LinkSelf) check() error {
	pub, err := base64.StdEncoding.DecodeString(s.Pub)
	switch {
	case !linkIDRE.MatchString(s.ID):
		return fmt.Errorf("%q isn't a server id", s.ID)
	case !linkHost.MatchString(s.Name) || s.URL != "https://"+s.Name:
		return fmt.Errorf("%q isn't a dashboard address", s.Name)
	case err != nil || len(pub) != ed25519.PublicKeySize:
		return errors.New("that isn't a public key")
	}
	if s.CA != "" {
		if _, err := caSum(s.CA); err != nil {
			return fmt.Errorf("its certificate authority: %v", err)
		}
	}
	return nil
}

// ---- codes ----

type linkCode struct {
	Hash    string `json:"hash"`
	Expires int64  `json:"expires"`
	Kind    string `json:"kind"`
	Role    string `json:"role,omitempty"`
	// Who made it: a dashboard admin, or whoever runs nook-admin on the server.
	By       string `json:"by,omitempty"`
	OnServer bool   `json:"onServer,omitempty"`
}

// madeBy: whether the code's maker is still an admin, so nobody who lost access gets back in by linking a server of
// their own. admins is each one's name and when their login was made: a code from before that is from an earlier
// login of the same name.
func (c linkCode) madeBy(admins map[string]string) bool {
	if c.OnServer {
		return true
	}
	created, isAdmin := admins[c.By]
	if c.By == "" || !isAdmin {
		return false
	}
	joined, err := time.Parse(time.RFC3339, created)
	made := time.Unix(c.Expires, 0).Add(-linkTTL)
	return err != nil || !made.Before(joined)
}

func codesPath() string { return filepath.Join(linkDir, "codes.json") }

func readCodes() []linkCode {
	var c []linkCode
	if b, err := os.ReadFile(codesPath()); err == nil {
		json.Unmarshal(b, &c)
	}
	now := time.Now().Unix()
	return slices.DeleteFunc(c, func(x linkCode) bool { return x.Expires < now })
}

func writeCodes(c []linkCode) error {
	os.MkdirAll(linkDir, 0o700)
	b, _ := json.Marshal(c)
	return config.WriteAtomic(codesPath(), b, 0o600)
}

// MadeOnServer is who made what nook-admin made: not a name a dashboard login can have.
const MadeOnServer = "(on the server)"

// LinkCode makes a one-time code another server takes to link with this one: kind LinkSame for another server
// of yours, or LinkManaged (with a role) to let that server's owner manage this one. The managed server always
// makes the code, so it always opts in. by is the dashboard admin who asked, or MadeOnServer.
func (h *Host) LinkCode(kind, role, by string) (string, error) {
	switch {
	case kind == LinkSame:
		role = ""
	case kind == LinkManaged && (role == RoleOperator || role == RoleAdmin):
	case kind == LinkManaged:
		return "", fmt.Errorf("a managed link is %s or %s, not %q", RoleOperator, RoleAdmin, role)
	default:
		return "", fmt.Errorf("unknown kind of link %q", kind)
	}
	me, err := linkSelf()
	if err != nil {
		return "", err
	}
	b := make([]byte, 32)
	rand.Read(b)
	secret := base64.RawURLEncoding.EncodeToString(b)
	linkMu.Lock()
	defer linkMu.Unlock()
	if err := writeCodes(append(readCodes(), linkCode{Hash: pairHash(secret), Expires: time.Now().Add(linkTTL).Unix(), Kind: kind, Role: role, By: by, OnServer: by == MadeOnServer})); err != nil {
		return "", err
	}
	code := "nooklink_" + me.Name + "/" + secret
	if me.CA != "" {
		sum, err := caSum(me.CA)
		if err != nil {
			return "", err
		}
		code += "/" + sum
	}
	return code, nil
}

// takeCode spends secret's code and returns it. One whose maker is no longer an admin is spent too, and refused.
func takeCode(secret string, admins map[string]string) (linkCode, error) {
	linkMu.Lock()
	defer linkMu.Unlock()
	codes := readCodes()
	h := pairHash(secret)
	for i, c := range codes {
		if subtle.ConstantTimeCompare([]byte(c.Hash), []byte(h)) == 1 {
			if err := writeCodes(slices.Delete(codes, i, i+1)); err != nil {
				return linkCode{}, err // it would work a second time
			}
			if !c.madeBy(admins) {
				return linkCode{}, errors.New("the person who made that link code is no longer an admin there. Ask for a new one")
			}
			return c, nil
		}
	}
	return linkCode{}, errors.New("that link code isn't this server's, or it's used or more than 24 hours old: make a new one")
}

// LinkHello is the code maker's side of joining: it records the other server and says who it is.
func (h *Host) LinkHello(secret string, other LinkSelf, admins map[string]string) (LinkSelf, error) {
	if err := other.check(); err != nil {
		return LinkSelf{}, err
	}
	me, err := linkSelf()
	if err != nil {
		return LinkSelf{}, err
	}
	if other.ID == me.ID {
		return LinkSelf{}, errors.New("that's this server's own code")
	}
	c, err := takeCode(secret, admins)
	if err != nil {
		return LinkSelf{}, err
	}
	kind := c.Kind
	if kind == LinkManaged {
		kind = LinkManager // here, the other server manages this one
	}
	if err := saveLink(Link{ID: other.ID, Name: other.Name, URL: other.URL, Pub: other.Pub, CA: other.CA, Kind: kind, Role: c.Role, Since: time.Now().Unix(), Told: addressMark(me)}); err != nil {
		return LinkSelf{}, err
	}
	if kind == LinkManager {
		linkAudit(Link{Name: other.Name}, "", "linked", fmt.Sprintf("manages this server as %s", c.Role), true)
	}
	me.Kind, me.Role = c.Kind, c.Role
	return me, nil
}

// linkClient talks to other servers (a var for tests).
var linkClient = &http.Client{Timeout: 15 * time.Minute}

// LinkJoin takes another server's code and links this server with it. For a managed server, entity is the client
// it belongs to here (its address when empty).
func (h *Host) LinkJoin(code, entity string) (Link, error) {
	m := linkRE.FindStringSubmatch(strings.TrimSpace(code))
	if m == nil {
		return Link{}, errors.New("a link code looks like nooklink_admin.example.com/…: make one on the other server's Server page")
	}
	me, err := linkSelf()
	if err != nil {
		return Link{}, err
	}
	if m[1] == me.Name {
		return Link{}, errors.New("that's this server's own code: take it to the other server")
	}
	// reached at its IP: fetch its certificate authority, and take it only if it's the one the code names
	ca := ""
	if m[3] != "" {
		if ca, err = fetchCA(m[1], m[3]); err != nil {
			return Link{}, err
		}
	}
	body, _ := json.Marshal(me)
	req, _ := http.NewRequest("POST", linkBase(m[1])+"/api/v1/link/hello", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+m[2])
	req.Header.Set("Content-Type", "application/json")
	var other LinkSelf
	if err := linkDo(linkHTTP(ca), req, m[1], &other); err != nil {
		return Link{}, err
	}
	if other.CA != ca {
		return Link{}, fmt.Errorf("%s gave a different certificate authority than its code names", m[1])
	}
	if err := other.check(); err != nil {
		return Link{}, fmt.Errorf("%s answered oddly: %v", m[1], err)
	}
	if other.Name != m[1] {
		return Link{}, fmt.Errorf("%s says it's %s", m[1], other.Name)
	}
	l := Link{ID: other.ID, Name: other.Name, URL: other.URL, Pub: other.Pub, CA: other.CA, Since: time.Now().Unix(), Told: addressMark(me)}
	switch {
	case other.Kind == LinkSame:
		l.Kind = LinkSame
	case other.Kind == LinkManaged && (other.Role == RoleOperator || other.Role == RoleAdmin):
		l.Kind, l.Role = LinkClient, other.Role
		l.Entity = strings.TrimSpace(entity)
		if l.Entity == "" || len(l.Entity) > 60 || strings.ContainsAny(l.Entity, "\n\r<>") {
			l.Entity = other.Name
		}
	default:
		return Link{}, fmt.Errorf("%s offered a kind of link this server doesn't know (%q): update nook here", m[1], other.Kind)
	}
	if err := saveLink(l); err != nil {
		return Link{}, err
	}
	if l.Kind == LinkClient {
		h.say("this server now manages %s (%s) as %s, for %s", l.Name, l.ID, l.Role, l.Entity)
	} else {
		h.say("linked with %s (%s)", l.Name, l.ID)
	}
	return l, nil
}

// linkBase is a server's https address from its dashboard address (a var for tests).
var linkBase = func(host string) string { return "https://" + host }

// fetchCA gets a server's certificate authority from its IP address, trusting nothing yet, and keeps it only if
// its fingerprint is sum (from the link code, which came by hand or over SSH).
func fetchCA(addr, sum string) (string, error) {
	c := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if linkInsecure != nil {
		c = linkInsecure
	}
	resp, err := c.Get(linkBase(addr) + "/api/v1/link/ca")
	if err != nil {
		return "", fmt.Errorf("couldn't reach %s: %v", addr, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	got, err := caSum(string(b))
	if resp.StatusCode != 200 || err != nil {
		return "", fmt.Errorf("%s didn't give its certificate authority", addr)
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(sum)) != 1 {
		return "", fmt.Errorf("%s's certificate authority isn't the one its code names: something else may be answering there", addr)
	}
	return string(b), nil
}

// linkInsecure replaces fetchCA's client in tests.
var linkInsecure *http.Client

// LinkCA is this server's certificate authority, when it's reached at its IP (empty otherwise).
func LinkCA() string {
	me, err := linkSelf()
	if err != nil {
		return ""
	}
	return me.CA
}

func linkDo(c *http.Client, req *http.Request, name string, out any) error {
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %v", name, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != 200 {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal(b, &e)
		return linkError{status: resp.StatusCode, msg: fmt.Sprintf("%s said: %s", name, cmp.Or(e.Error, resp.Status))}
	}
	if out == nil {
		return nil
	}
	if raw, ok := out.(*json.RawMessage); ok {
		*raw = append((*raw)[:0], b...)
		return nil
	}
	return json.Unmarshal(b, out)
}

type linkError struct {
	status int
	msg    string
}

func (e linkError) Error() string { return e.msg }

// ---- signing and checking ----

// linkMessage is what a signature covers. A nonce (Nook-Nonce), when sent, goes on the end: without one, two
// requests alike in the same second sign the same, and the second is taken for a replay. Requests that carry a
// body make it differ there instead (an rpc's nonce field), which servers before nonces still check.
func linkMessage(from, to, method, path, ts string, body []byte, nonce string) []byte {
	sum := sha256.Sum256(body)
	parts := []string{"nook-link/1", from, to, method, path, ts, hex.EncodeToString(sum[:])}
	if nonce != "" {
		parts = append(parts, nonce)
	}
	return []byte(strings.Join(parts, "\n"))
}

// LinkSend sends a signed request to a linked server and returns its answer's body.
func LinkSend(id, method, path string, body []byte) (json.RawMessage, error) {
	l, ok := FindLink(id)
	if !ok {
		return nil, fmt.Errorf("this server isn't linked with %s", id)
	}
	return linkSendTo(context.Background(), l, method, path, body)
}

func linkSendTo(ctx context.Context, l Link, method, path string, body []byte) (json.RawMessage, error) {
	k, err := linkKey()
	if err != nil {
		return nil, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := ed25519.Sign(k, linkMessage(serverID(), l.ID, method, path, ts, body, ""))
	req, _ := http.NewRequestWithContext(ctx, method, linkBase(l.Name)+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Nook-Link", serverID())
	req.Header.Set("Nook-Time", ts)
	req.Header.Set("Nook-Signature", base64.StdEncoding.EncodeToString(sig))
	var out json.RawMessage
	if err := linkDo(linkHTTP(l.CA), req, l.Name, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// LinkUpdate takes a linked server's new address (and certificate authority, or none once it has a real
// certificate), as it announces after its dashboard's address changes.
func LinkUpdate(s LinkSigned) (Link, error) {
	l, err := LinkCheck(s)
	if err != nil {
		return Link{}, err
	}
	var other LinkSelf
	if err := json.Unmarshal(s.Body, &other); err != nil {
		return Link{}, errors.New("bad request")
	}
	if err := other.check(); err != nil {
		return Link{}, err
	}
	if other.ID != l.ID || other.Pub != l.Pub {
		return Link{}, errors.New("a server can change its address, not who it is")
	}
	moved := l
	moved.Name, moved.URL, moved.CA = other.Name, other.URL, other.CA
	before, after, err := moveLink(l.ID, linkEvent{name: linkMoved, link: moved})
	if err != nil {
		return Link{}, err
	}
	if before.Name != after.Name || before.CA != after.CA {
		linkAudit(*before, "", "address", fmt.Sprintf("%s is now at %s", before.Name, after.Name), true)
	}
	return *after, nil
}

// LinkSigned is what a signed request carries, as the dashboard hands it to the helper to check.
type LinkSigned struct {
	From, Time, Signature, Method, Path, Nonce string
	Body                                       []byte
}

var (
	seenMu   sync.Mutex
	seenSigs = map[string]int64{} // signatures already taken, until they'd be too old anyway
)

var errNotLinked = errors.New("this server isn't linked with yours (any more)")

// LinkCheckStatus is the HTTP status for a LinkCheck error. Only a request from no linked server is 401, which
// the dashboard counts toward throttling its address. A known link whose signature, time or nonce doesn't check out
// is 403: guessing an Ed25519 signature isn't something throttling slows, and the usual cause is two servers on
// nook versions that sign differently, which shouldn't lock the newer one out of the older one.
func LinkCheckStatus(err error) int {
	if errors.Is(err, errNotLinked) {
		return 401
	}
	return 403
}

// LinkCheck says whether a signed request really comes from a linked server, and returns that link as it is once
// the signature has checked out: one removed meanwhile isn't linked.
func LinkCheck(s LinkSigned) (Link, error) {
	l, ok := FindLink(s.From)
	if !ok {
		return Link{}, errNotLinked
	}
	ts, err := strconv.ParseInt(s.Time, 10, 64)
	if err != nil || time.Since(time.Unix(ts, 0)).Abs() > linkSkew {
		return Link{}, errors.New("the request's time is more than 5 minutes off this server's clock")
	}
	pub, _ := base64.StdEncoding.DecodeString(l.Pub)
	sig, err := base64.StdEncoding.DecodeString(s.Signature)
	if err != nil || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, linkMessage(s.From, serverID(), s.Method, s.Path, s.Time, s.Body, s.Nonce), sig) {
		return Link{}, fmt.Errorf("the request from %s has a signature that doesn't check out; if the two servers run different nook versions, update the older one", l.Name)
	}
	seenMu.Lock()
	now := time.Now().Unix()
	for k, exp := range seenSigs {
		if exp < now {
			delete(seenSigs, k)
		}
	}
	if _, dup := seenSigs[s.Signature]; dup {
		seenMu.Unlock()
		return Link{}, errors.New("that request was already taken")
	}
	seenSigs[s.Signature] = now + int64(2*linkSkew/time.Second)
	seenMu.Unlock()
	_, current, err := moveLink(l.ID, linkEvent{name: linkHeardFrom, link: l, at: now})
	if err != nil {
		return Link{}, err
	}
	return *current, nil
}

// linkRefused are ops another server may never run here: the links themselves, moves and setups, deploys.
var linkRefused = map[string]bool{"pairStep": true, "deploy": true, "undeploy": true, "tokenApp": true, "appTokenCheck": true, "ciEnv": true,
	"serverScan": true, "serverSetup": true, "serverSetupStatus": true, "serverSetupInfo": true,
	"appMoveStart": true, "appMoves": true, "appMoveCallOff": true, "appMovePutAway": true}

// operatorOps is what a manager with the operator role may run: deploys, the store, env, domains and
// certificates, system and nook updates, logs, and looking. Not: deleting or moving apps, users (they're never
// sent), backups' settings or restores, catalogs, public ports, the dashboard's address, restarting the server.
var operatorOps = map[string]bool{
	"overview": true, "headroom": true, "domains": true, "createApp": true, "syncApp": true, "syncAll": true, "reloadCaddy": true,
	"siteOp": true, "siteLogs": true, "syncLog": true, "instructions": true, "appDocs": true, "setRepo": true, "setLogin": true, "setLimits": true,
	"envGet": true, "envApply": true, "tokenList": true, "tokenCreate": true, "tokenRevoke": true, "appTokens": true, "appTokenRevoke": true,
	"grant": true, "setDefaultDomain": true, "dnsPlan": true, "dnsSet": true, "notFoundGet": true, "notFoundSet": true,
	"certs": true, "certSet": true, "certRemove": true, "caddyPlugin": true, "caddyUpgrade": true,
	"store": true, "storeJobs": true, "storeImage": true, "storeInstall": true, "storeUpdate": true, "storePolicy": true,
	"services": true, "bind": true, "unbind": true, "directory": true, "directorySet": true,
	"updateStatus": true, "updateJob": true, "updateNow": true, "updateCheck": true,
	"systemStatus": true, "systemCheck": true, "systemUpdate": true, "systemAuto": true,
	"backupStatus": true, "backupRun": true, "backupSnapshots": true, "appDisk": true,
}

// managerRefused is what no manager runs, admin or not: backups' settings (a client's backups go only where the
// client set them, #111), taking an app's data off the server, and making an app token, which reads an app's data.
var managerRefused = map[string]bool{"backupSetup": true, "appMoveOut": true, "appMoveIn": true, "appMoveStep": true, "appMoveByHand": true, "appTokenCreate": true}

// LinkAllowed says whether a linked server may run op here.
func LinkAllowed(l Link, op string) error {
	if linkRefused[op] || strings.HasPrefix(op, "link") {
		return fmt.Errorf("%s can't be run from another server", op)
	}
	if !rpc.Ops[op] {
		return fmt.Errorf("unknown operation %q", op)
	}
	switch l.Kind {
	case LinkSame:
		return nil
	case LinkManager:
		if managerRefused[op] || (l.Role != RoleAdmin && !operatorOps[op]) {
			return fmt.Errorf("%s manages this server as %s, which doesn't include %s", l.Name, cmp.Or(l.Role, "nothing"), op)
		}
		return nil
	}
	return fmt.Errorf("%s can't run anything on this server (it's one this server manages)", l.Name)
}

// LinkServe runs a linked server's helper request here, once its signature has checked out.
func LinkServe(s LinkSigned) rpc.Response {
	l, err := LinkCheck(s)
	if err != nil {
		return rpc.Response{Error: err.Error(), Status: LinkCheckStatus(err)}
	}
	var req rpc.Request
	if err := json.Unmarshal(s.Body, &req); err != nil {
		return rpc.Response{Error: "bad request", Status: 400}
	}
	err = LinkAllowed(l, req.Op)
	if l.Kind == LinkManager {
		linkAudit(l, req.By, req.Op, auditDetail(req.Params), err == nil)
	}
	if err != nil {
		return rpc.Response{Error: err.Error(), Status: 403}
	}
	req.By = cmp.Or(req.By, "someone") + "@" + l.Name
	req.Secret = ""
	return Dispatch(&req)
}

// LinkRemove ends the link with id here, with whatever is open over it, and then tells the other server (best
// effort: this one refuses it from here on either way).
func (h *Host) LinkRemove(id string, tell bool) error {
	l, _, err := moveLink(id, linkEvent{name: linkRemoved})
	if errors.Is(err, errNotLinked) {
		return fmt.Errorf("this server isn't linked with %s", id)
	}
	if err != nil {
		return err
	}
	h.say("unlinked %s", l.Name)
	if l.Kind == LinkManager {
		linkAudit(*l, "", "unlinked", "", true)
	}
	if err := linksChanged(); err != nil {
		h.say("couldn't reach nook's helper (%v). If %s has a page open on this server, it can stay open until you run: systemctl restart nook-helper", err, l.Name)
	}
	if tell {
		ctx, cancel := context.WithTimeout(context.Background(), linkNoteTimeout)
		defer cancel()
		if _, err := linkSendTo(ctx, *l, "POST", "/api/v1/link/bye", []byte("{}")); err != nil {
			h.say("couldn't tell %s (%v): it keeps its side until it's removed there too, but this server refuses it", l.Name, err)
		}
	}
	return nil
}

// LinkInfo is this server and its links, for the dashboard.
type LinkInfo struct {
	Self  *LinkSelf `json:"self,omitempty"`
	Error string    `json:"error,omitempty"` // why this server can't link yet
	Links []Link    `json:"links"`
}

func GetLinks() LinkInfo {
	i := LinkInfo{Links: Links()}
	if i.Links == nil {
		i.Links = []Link{}
	}
	if me, err := linkSelf(); err != nil {
		i.Error = err.Error()
	} else {
		i.Self = &me
	}
	return i
}

// LinkSignedHeaders are the headers of a signed request with no body, and where to send it: for opening a
// websocket to a linked server, which the dashboard dials itself.
type LinkSignedHeaders struct {
	URL     string            `json:"url"`
	CA      string            `json:"ca,omitempty"` // trust only this there
	Headers map[string]string `json:"headers"`
}

// LinkSign signs a bodiless request to a linked server's path.
func LinkSign(id, method, path string) (LinkSignedHeaders, error) {
	l, ok := FindLink(id)
	if !ok {
		return LinkSignedHeaders{}, fmt.Errorf("this server isn't linked with %s", id)
	}
	k, err := linkKey()
	if err != nil {
		return LinkSignedHeaders{}, err
	}
	ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), token.Nonce()
	sig := ed25519.Sign(k, linkMessage(serverID(), l.ID, method, path, ts, nil, nonce))
	return LinkSignedHeaders{URL: linkBase(l.Name) + path, CA: l.CA, Headers: map[string]string{
		"Nook-Link": serverID(), "Nook-Time": ts, "Nook-Nonce": nonce, "Nook-Signature": base64.StdEncoding.EncodeToString(sig),
	}}, nil
}

// LinkPolicy says whether linked server id may run op here, for one thing it asks for over a websocket it has
// already opened (signed); a manager's asking is audited like any other request.
func LinkPolicy(id, by, op, detail string) (Link, error) {
	l, ok := FindLink(id)
	if !ok {
		return Link{}, errNotLinked
	}
	err := LinkAllowed(l, op)
	if l.Kind == LinkManager {
		linkAudit(l, by, op, detail, err == nil)
	}
	return l, err
}

// LinkLive relays a live topic from linked server id (live.go in web): the dashboard's own process can't reach the
// network (its unit has IPAddressDeny=any), so the helper holds the websocket, sends the subscription (sub, as
// the dashboard wrote it) and passes each message on with send. Every 25 seconds it pings the other server and
// sends an empty line on, so a dashboard that's hung up ends it.
func LinkLive(id string, sub []byte, send func(any) error) error {
	hold, err := holdLink(id)
	if err != nil {
		return fmt.Errorf("this server isn't linked with %s", id)
	}
	defer hold.release()
	h, err := LinkSign(id, "GET", "/api/v1/link/ws")
	if err != nil {
		return err
	}
	hdr := http.Header{}
	for k, v := range h.Headers {
		hdr.Set(k, v)
	}
	c, err := linkWS(h.URL, hdr, h.CA)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %v", id, err)
	}
	defer c.Close()
	if err := c.WriteText(sub); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	gone := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-hold.ended:
				c.Close()
				return
			case <-time.After(linkHoldKeepAlive):
				c.Ping()
				if send(struct{}{}) != nil { // the dashboard hung up
					close(gone)
					c.Close()
					return
				}
			}
		}
	}()
	for {
		b, err := c.ReadText()
		if err != nil {
			select {
			case <-gone:
				return nil
			case <-hold.ended:
				return fmt.Errorf("this server isn't linked with %s any more", id)
			default:
			}
			return fmt.Errorf("lost the connection to %s", id)
		}
		if send(json.RawMessage(b)) != nil {
			return nil
		}
	}
}

// linkWS opens a websocket to a linked server, trusting only its certificate authority when it's reached at its
// IP (a var for tests).
var linkWS = func(u string, h http.Header, ca string) (*ws.Conn, error) {
	if ca == "" {
		return ws.Dial(u, h, nil)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(ca)) {
		return nil, errors.New("its certificate authority isn't readable")
	}
	return ws.Dial(u, h, &tls.Config{RootCAs: pool})
}

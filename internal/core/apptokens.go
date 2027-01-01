package core

// App tokens: made in the dashboard for an app that hands out access of its own, like uploads to Files or reading
// Reports. The app's nook.json (or catalog entry) says what its tokens can be for and names its scopes:
//
//	"tokens": {"for": ["app", "all"], "scopes": {"read": "Read problems", "resolve": "Mark problems done"}}
//
// nook makes, stores, checks and revokes them. A request with one reaches the app with X-Nook-Token-For (all,
// app:NAME or name:NAME) and X-Nook-Token-Scopes, never the token. What a scope allows is the app's to decide.
//
// A name is reserved here for something that isn't an app on this server: a project hosted elsewhere, a shared
// folder. No app can be created with a reserved name, so it can't take over what the name's tokens reach.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/token"
)

const (
	tokenForAll  = "all"
	tokenForApp  = "app"
	tokenForName = "name"

	appTokenRandomBytes   = 32
	appTokenIDLength      = 12 // the start of its hash: enough to name it, useless to use it
	maxTokenScopes        = 20
	maxScopeDescription   = 100
	appTokenUsedPrecision = time.Hour // so requests don't write every time
)

var (
	appTokensFile     = "/etc/nook/app-tokens.json"
	appTokensUsedFile = filepath.Join(config.LibDir, "app-tokens-used.json")
	tokenSpecsDir     = config.StateDir

	scopeRE = regexp.MustCompile(`^[a-z][a-z0-9:_-]{0,30}$`)

	errUnknownAppToken = errors.New("unknown token")
	appTokensUsedMutex sync.Mutex
)

// TokenSpec is "tokens" in nook.json or a catalog entry.
type TokenSpec struct {
	For    []string          `json:"for"`
	Scopes map[string]string `json:"scopes"` // scope -> what it allows, as the dashboard shows it
}

func (spec TokenSpec) check() error {
	if len(spec.For) == 0 {
		return errors.New(`tokens.for lists what a token can be for: "app", "name" or "all"`)
	}
	for i, kind := range spec.For {
		if kind != tokenForApp && kind != tokenForName && kind != tokenForAll {
			return fmt.Errorf(`tokens.for can only have "app", "name" and "all", not %q`, kind)
		}
		if slices.Contains(spec.For[:i], kind) {
			return fmt.Errorf("tokens.for has %q twice", kind)
		}
	}
	if len(spec.Scopes) == 0 || len(spec.Scopes) > maxTokenScopes {
		return fmt.Errorf(`tokens.scopes needs 1 to %d scopes, like {"read": "List and download"}`, maxTokenScopes)
	}
	for scope, description := range spec.Scopes {
		if !scopeRE.MatchString(scope) {
			return fmt.Errorf("tokens.scopes: %q should be a lowercase letter, then up to 30 of a-z 0-9 : _ -", scope)
		}
		if strings.TrimSpace(description) == "" || len(description) > maxScopeDescription {
			return fmt.Errorf("tokens.scopes: say what %s allows, in up to %d characters", scope, maxScopeDescription)
		}
	}
	return nil
}

// AppToken is one app token, without its hash.
type AppToken struct {
	ID      string   `json:"id"`
	App     string   `json:"app"` // the app that made room for it, and its site
	Site    string   `json:"site"`
	Label   string   `json:"label"`
	For     string   `json:"for"` // all, app:NAME or name:NAME
	Scopes  []string `json:"scopes"`
	By      string   `json:"by"`
	Created int64    `json:"created"`
	Used    int64    `json:"used,omitempty"`
}

type storedAppToken struct {
	Hash string `json:"hash"`
	AppToken
}

type appTokenStore struct {
	Names  []string         `json:"names"`
	Tokens []storedAppToken `json:"tokens"`
}

// readAppTokens fails on a file it can't read rather than calling it empty: the next write would drop every token.
func readAppTokens() (appTokenStore, error) {
	var store appTokenStore
	content, err := os.ReadFile(appTokensFile)
	if errors.Is(err, fs.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return store, err
	}
	if err := json.Unmarshal(content, &store); err != nil {
		return store, fmt.Errorf("%s: %w", appTokensFile, err)
	}
	return store, nil
}

func writeAppTokens(store appTokenStore) error {
	content, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteAtomic(appTokensFile, append(content, '\n'), 0o600)
}

// changeAppTokens runs change on the store and saves it, holding nook's lock.
func changeAppTokens(change func(store *appTokenStore) error) error {
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	return changeAppTokensLocked(change)
}

func changeAppTokensLocked(change func(store *appTokenStore) error) error {
	store, err := readAppTokens()
	if err != nil {
		return err
	}
	if err := change(&store); err != nil {
		return err
	}
	return writeAppTokens(store)
}

// ---- what each app's tokens can be, as sync last saw it ----

func tokenSpecsPath(app string) string { return filepath.Join(tokenSpecsDir, app+".tokens.json") }

func recordTokenSpecs(app string, specs map[string]TokenSpec) {
	if len(specs) == 0 {
		os.Remove(tokenSpecsPath(app))
		return
	}
	content, _ := json.Marshal(specs)
	config.WriteAtomic(tokenSpecsPath(app), content, 0o600)
}

func readTokenSpecs(app string) map[string]TokenSpec {
	specs := map[string]TokenSpec{}
	if content, err := os.ReadFile(tokenSpecsPath(app)); err == nil {
		json.Unmarshal(content, &specs)
	}
	return specs
}

// ---- who's asking ----

// tokenUser is the dashboard user behind a request: an admin, or a member with some apps.
type tokenUser struct {
	name   string
	member bool
	apps   []string
}

func tokenUserOf(req *rpc.Request) tokenUser {
	return tokenUser{name: req.By, member: req.Params["member"] == "true", apps: strings.Fields(req.Params["memberApps"])}
}

func (user tokenUser) canUse(app string) bool { return !user.member || slices.Contains(user.apps, app) }

// canSee is false for a token that's for an app user has no access to, so its name isn't shown either.
func (user tokenUser) canSee(found AppToken) bool {
	kind, name, _ := strings.Cut(found.For, ":")
	return user.canUse(found.App) && (kind != tokenForApp || user.canUse(name))
}

// ---- making, listing, revoking ----

// AppTokenRequest is what the dashboard's form sends.
type AppTokenRequest struct {
	App, Site, Label, For string
	Scopes                []string
}

func appTokenCreate(user tokenUser, wanted AppTokenRequest) (string, AppToken, error) {
	if !user.canUse(wanted.App) {
		return "", AppToken{}, fmt.Errorf("your login can't use %s", wanted.App)
	}
	spec, found := readTokenSpecs(wanted.App)[wanted.Site]
	if !found {
		return "", AppToken{}, fmt.Errorf("%s has no site %q that takes tokens", wanted.App, wanted.Site)
	}
	label := strings.TrimSpace(wanted.Label)
	if label == "" || !labelRE.MatchString(label) {
		return "", AppToken{}, errors.New("label: 1 to 40 of letters, digits, space . _ @ / : -")
	}
	scopes := slices.Compact(slices.Sorted(slices.Values(wanted.Scopes)))
	if len(scopes) == 0 {
		return "", AppToken{}, errors.New("pick at least one thing the token can do")
	}
	for _, scope := range scopes {
		if _, known := spec.Scopes[scope]; !known {
			return "", AppToken{}, fmt.Errorf("%s has no scope %q", wanted.App, scope)
		}
	}
	kind, name, _ := strings.Cut(wanted.For, ":")
	if !slices.Contains(spec.For, kind) {
		return "", AppToken{}, fmt.Errorf("%s doesn't take tokens for %q", wanted.App, wanted.For)
	}

	random := make([]byte, appTokenRandomBytes)
	if _, err := rand.Read(random); err != nil {
		return "", AppToken{}, err
	}
	secret := token.AppPrefix + base64.RawURLEncoding.EncodeToString(random)
	hash := hashToken(secret)
	made := AppToken{ID: hash[:appTokenIDLength], App: wanted.App, Site: wanted.Site, Label: label, For: wanted.For,
		Scopes: scopes, By: user.name, Created: time.Now().Unix()}
	err := changeAppTokens(func(store *appTokenStore) error {
		if err := store.allowFor(kind, name, wanted.For, user); err != nil {
			return err
		}
		store.Tokens = append(store.Tokens, storedAppToken{hash, made})
		return nil
	})
	if err != nil {
		return "", AppToken{}, err
	}
	return secret, made, nil
}

// allowFor checks what a new token is for, and reserves a new name when user may.
func (store *appTokenStore) allowFor(kind, name, wanted string, user tokenUser) error {
	switch kind {
	case tokenForAll:
		if wanted != tokenForAll {
			return fmt.Errorf("%q isn't something a token can be for", wanted)
		}
		return nil
	case tokenForApp:
		if !user.canUse(name) {
			return fmt.Errorf("your login can't use %s", name)
		}
		_, err := LookupApp(name)
		return err
	}
	if slices.Contains(store.Names, name) {
		return nil
	}
	if !names.Reserved(name) {
		return errors.New("name: up to 63 of a-z 0-9 -, not starting with -")
	}
	if user.member {
		return fmt.Errorf("%s isn't a name here yet, and only an admin can add one", name)
	}
	if _, err := LookupApp(name); err == nil {
		return fmt.Errorf("%s is an app here: make the token for the app", name)
	}
	store.Names = append(store.Names, name)
	sort.Strings(store.Names)
	return nil
}

func appTokenRevoke(user tokenUser, id string) (AppToken, error) {
	var revoked AppToken
	err := changeAppTokens(func(store *appTokenStore) error {
		i := slices.IndexFunc(store.Tokens, func(t storedAppToken) bool { return t.ID == id })
		if i < 0 || !user.canSee(store.Tokens[i].AppToken) {
			return fmt.Errorf("no token %s", id)
		}
		revoked = store.Tokens[i].AppToken
		store.Tokens = slices.Delete(store.Tokens, i, i+1)
		return nil
	})
	return revoked, err
}

// releaseName lets an app take name again. Not while a token is for it.
func releaseName(name string) error {
	return changeAppTokens(func(store *appTokenStore) error {
		i := slices.Index(store.Names, name)
		if i < 0 {
			return fmt.Errorf("%s isn't a reserved name", name)
		}
		for _, t := range store.Tokens {
			if t.For == tokenForName+":"+name {
				return fmt.Errorf("token %s (%s) is for %s: revoke it first", t.ID, t.Label, name)
			}
		}
		store.Names = slices.Delete(store.Names, i, i+1)
		return nil
	})
}

// checkNameFree refuses an app name that's reserved. Call it holding nook's lock.
func checkNameFree(app string) error {
	if err := notMoving(app); err != nil {
		return err
	}
	store, err := readAppTokens()
	if err != nil {
		return err
	}
	if slices.Contains(store.Names, app) {
		return fmt.Errorf("%s is a reserved name, so an app can't take it: remove the name on the Tokens page first", app)
	}
	return nil
}

// appTokensDropApp removes a deleted app's tokens and the ones for it, so a new app with its name starts with none.
// Call it holding nook's lock.
func appTokensDropApp(app string) error {
	return changeAppTokensLocked(func(store *appTokenStore) error {
		store.Tokens = slices.DeleteFunc(store.Tokens, func(t storedAppToken) bool {
			return t.App == app || t.For == tokenForApp+":"+app
		})
		return nil
	})
}

// TokenIssuer is a site that takes app tokens.
type TokenIssuer struct {
	App    string            `json:"app"`
	Site   string            `json:"site"`
	Host   string            `json:"host"`
	For    []string          `json:"for"`
	Scopes map[string]string `json:"scopes"`
}

// AppTokensView is the Tokens page (appTokens).
type AppTokensView struct {
	Issuers []TokenIssuer `json:"issuers"`
	Tokens  []AppToken    `json:"tokens"` // newest first
	Apps    []string      `json:"apps"`
	Names   []string      `json:"names"`
}

// AppTokenMade is a new token (appTokenCreate): shown this once.
type AppTokenMade struct {
	Token string   `json:"token"`
	Info  AppToken `json:"info"`
}

func appTokensView(user tokenUser) (AppTokensView, error) {
	store, err := readAppTokens()
	if err != nil {
		return AppTokensView{}, err
	}
	view := AppTokensView{Issuers: []TokenIssuer{}, Tokens: []AppToken{}, Apps: []string{}, Names: append([]string{}, store.Names...)}
	domain := config.Load().BaseDomain
	for _, app := range Apps() {
		if !user.canUse(app) {
			continue
		}
		view.Apps = append(view.Apps, app)
		for site, spec := range readTokenSpecs(app) {
			view.Issuers = append(view.Issuers, TokenIssuer{App: app, Site: site, Host: names.HostOf(site, domain), For: spec.For, Scopes: spec.Scopes})
		}
	}
	sort.Slice(view.Issuers, func(i, j int) bool { return view.Issuers[i].Host < view.Issuers[j].Host })
	if user.member && len(view.Issuers) == 0 {
		view.Apps, view.Names = []string{}, []string{}
	}
	used := readAppTokensUsed()
	for _, stored := range store.Tokens {
		if user.canSee(stored.AppToken) {
			stored.Used = used[stored.ID]
			view.Tokens = append(view.Tokens, stored.AppToken)
		}
	}
	sort.SliceStable(view.Tokens, func(i, j int) bool { return view.Tokens[i].Created > view.Tokens[j].Created })
	return view, nil
}

// ---- checking ----

// checkAppToken finds the token secret is, if it's one for app's site.
func checkAppToken(app, site, secret string) (AppToken, error) {
	if !token.IsApp(secret) {
		return AppToken{}, errUnknownAppToken
	}
	store, err := readAppTokens()
	if err != nil {
		return AppToken{}, err
	}
	hash := hashToken(secret)
	for _, stored := range store.Tokens {
		if stored.Hash == hash && stored.App == app && stored.Site == site {
			noteAppTokenUsed(stored.ID, time.Now())
			return stored.AppToken, nil
		}
	}
	return AppToken{}, errUnknownAppToken
}

func readAppTokensUsed() map[string]int64 {
	used := map[string]int64{}
	if content, err := os.ReadFile(appTokensUsedFile); err == nil {
		json.Unmarshal(content, &used)
	}
	return used
}

// noteAppTokenUsed is apart from the tokens, so a request never waits for nook's lock.
func noteAppTokenUsed(id string, now time.Time) {
	appTokensUsedMutex.Lock()
	defer appTokensUsedMutex.Unlock()
	used, at := readAppTokensUsed(), now.Truncate(appTokenUsedPrecision).Unix()
	if used[id] == at {
		return
	}
	used[id] = at
	content, _ := json.Marshal(used)
	if err := config.WriteAtomic(appTokensUsedFile, content, 0o600); err != nil {
		log.Printf("noting an app token's use: %v", err)
	}
}

// appTokenCheck answers nook-web's check of a request's token for a site.
func appTokenCheck(req *rpc.Request) rpc.Response {
	found, err := checkAppToken(req.Params["app"], req.Params["site"], req.Secret)
	if errors.Is(err, errUnknownAppToken) {
		return deployFail(401, "unknown token")
	}
	if err != nil {
		log.Printf("checking an app token: %v", err)
		return deployFail(500, "couldn't check the token")
	}
	return data(map[string]any{"for": found.For, "scopes": found.Scopes}, nil)
}

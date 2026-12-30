package web

// App tokens (core/apptokens.go): the dashboard's page for them, and the check on each request that has one.

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/token"
)

const (
	appTokenTimeout      = time.Minute
	appTokenCheckTimeout = 10 * time.Second
)

// appTokens runs op for admins, and for members with only their own apps.
func (s *Server) appTokens(op string, keys ...string) func(*ctx) (any, error) {
	return func(c *ctx) (any, error) {
		params := map[string]string{}
		for _, key := range keys {
			params[key] = c.str(key)
			if value, inPath := c.params[key]; inPath {
				params[key] = value
			}
		}
		server := c.r.Header.Get("X-Nook-Server")
		if user := s.Store.Users()[c.me]; !user.Admin() {
			if server != "" {
				return nil, fail(403, "Only admins can do that.")
			}
			params["member"], params["memberApps"] = "true", strings.Join(user.Apps, " ")
		}
		req := rpc.Request{Op: op, By: c.me, Params: params}
		var resp *rpc.Response
		var err error
		if server != "" {
			resp, err = s.call(server, c.me, req)
		} else if resp, err = rpc.Call(s.Socket, req, appTokenTimeout); err != nil {
			err = fail(502, err.Error())
		}
		if err != nil {
			return nil, err
		}
		if resp.Error != "" {
			return nil, fail(orDefault(resp.Status, 400), resp.Error)
		}
		return resp.Data, nil
	}
}

// checkAppToken answers Caddy's check when the request carries an app token and the site takes them (issuer is
// APP/SITE): 204 with what it's for and its scopes, or why not. False when there's none, for the other checks.
func (s *Server) checkAppToken(w http.ResponseWriter, r *http.Request) bool {
	// on every answer, so Caddy never leaves the app a value the client sent
	w.Header()["X-Nook-Token-For"], w.Header()["X-Nook-Token-Scopes"] = []string{""}, []string{""}
	app, site, _ := strings.Cut(r.URL.Query().Get("issuer"), "/")
	secret := authorizationSecret(r)
	if !names.App(app) || !names.Site(site) || !token.IsApp(secret) {
		return false
	}
	w.Header()["X-Nook-App"], w.Header()["X-Nook-User"], w.Header()["X-Nook-Pass"] = []string{""}, []string{""}, []string{""}
	ip := clientIP(r)
	if err := s.throttled(ip); err != nil {
		refused := err.(httpError)
		apiError(w, refused.status, "%s", refused.msg)
		return true
	}
	resp, err := rpc.Call(s.Socket, rpc.Request{Op: "appTokenCheck", By: "api", Secret: secret, Params: map[string]string{"app": app, "site": site}}, appTokenCheckTimeout)
	if err != nil {
		apiError(w, 502, "%v", err)
		return true
	}
	if resp.Error != "" {
		if resp.Status == 401 {
			s.failed(ip)
			w.Header().Set("WWW-Authenticate", `Basic realm="nook"`)
		}
		apiError(w, orDefault(resp.Status, 500), "%s", resp.Error)
		return true
	}
	var found struct {
		For    string   `json:"for"`
		Scopes []string `json:"scopes"`
	}
	if err := json.Unmarshal(resp.Data, &found); err != nil || found.For == "" {
		apiError(w, 502, "couldn't check the token")
		return true
	}
	w.Header().Set("X-Nook-Token-For", found.For)
	w.Header().Set("X-Nook-Token-Scopes", strings.Join(found.Scopes, " "))
	w.WriteHeader(204)
	return true
}

package web

// An app's own docs (core/appdocs.go), for admins and for people who may use the app.

import (
	"net/http"
	"time"

	"github.com/sparkstonepdx/nook/internal/rpc"
)

const appDocsTimeout = time.Minute

func (s *Server) appDocs(c *ctx) (any, error) {
	app := c.params["app"]
	server := c.r.Header.Get("X-Nook-Server")
	if user := s.Store.Users()[c.me]; !user.Admin() && (server != "" || !user.CanUse(app)) {
		return nil, fail(http.StatusForbidden, "You don't have access to that app.")
	}
	req := rpc.Request{Op: "appDocs", By: c.me, Params: map[string]string{"app": app}}
	var resp *rpc.Response
	var err error
	if server != "" {
		resp, err = s.call(server, c.me, req)
	} else if resp, err = rpc.Call(s.Socket, req, appDocsTimeout); err != nil {
		err = fail(http.StatusBadGateway, err.Error())
	}
	if err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, fail(orDefault(resp.Status, http.StatusBadRequest), resp.Error)
	}
	return resp.Data, nil
}

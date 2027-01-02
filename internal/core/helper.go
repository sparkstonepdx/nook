package core

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/grants"
	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/notfound"
	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/update"
)

// UpdateHooks lets the updater plug into the helper without an import cycle.
var UpdateHooks struct {
	Status func() (any, error)
	Check  func() (any, error) // ask GitHub now
	Now    func(out *bytes.Buffer) error
	Job    func() any                    // the update that's going, or the last one
	Notify func(title, msg string) error // a push to the admin's phone (update.Notify)
}

// ServeHelper runs the root helper: a unix socket only root and the dashboard's user may use.
func ServeHelper() error {
	web, err := user.Lookup(config.WebUser)
	if err != nil {
		return fmt.Errorf("user %s missing; run nook-admin install", config.WebUser)
	}
	webUID, _ := strconv.Atoi(web.Uid)
	webGID, _ := strconv.Atoi(web.Gid)
	dir := filepath.Dir(config.HelperSocket)
	os.MkdirAll(dir, 0o750)
	os.Chown(dir, 0, webGID)
	os.Chmod(dir, 0o750)
	inHelper = true // before anything that asks for work only the helper does
	// while this version is being tried, it only answers: what it did to the apps couldn't be undone
	trying := update.Trying()
	waiting.Store(trying)
	if !trying {
		startWork()
	}
	os.Remove(config.HelperSocket)
	ln, err := net.Listen("unix", config.HelperSocket)
	if err != nil {
		return err
	}
	if trying {
		go func() {
			update.Settled()
			startWork()
			watchServer()
		}()
	} else {
		watchServer()
	}
	os.Chown(config.HelperSocket, 0, webGID)
	os.Chmod(config.HelperSocket, 0o660)
	log.Printf("helper listening on %s", config.HelperSocket)
	go RunDiskSampler()
	go RunSampler()
	for {
		c, err := ln.Accept()
		if err != nil {
			continue
		}
		go handleHelper(c.(*net.UnixConn), webUID)
	}
}

// startWork goes on with what the last helper was doing. Before anyone can ask for more: requests that change things
// are refused until it's run.
func startWork() {
	if WatchSites() {
		go retirePathUnits()
	}
	if _, err := FollowUpdates(log.Writer()); err != nil {
		log.Printf("couldn't follow the Store's updates: %v", err)
	}
	// after those two, which go on with the apps these start
	(&Host{S: config.Load(), Out: log.Writer()}).recoverMove()
	recoverAppMoves()
	recoverMigrations()
	go recoverFrozen()
	waiting.Store(false)
}

func watchServer() {
	go func() {
		if err := RestartStale(log.Writer(), false); err != nil {
			log.Print(err)
		}
	}()
	go WatchWildcards()
	go WatchAppTLS()
	go WatchOwnDNS()
	go WatchLinkAddress()
	go SweepStoreScratch()
	go (&Host{Out: log.Writer()}).EnsureServerPackages()
}

// waiting is whether the helper leaves its work, and requests that change things, until this version is accepted.
var waiting atomic.Bool

func peerUID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *syscall.Ucred
	var cerr error
	raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if cerr != nil {
		return -1, cerr
	}
	return int(cred.Uid), nil
}

// helperTimeLimit is how long most ops have to answer (a var for tests).
var helperTimeLimit = 10 * time.Minute

func handleHelper(c *net.UnixConn, webUID int) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(helperTimeLimit))
	uid, err := peerUID(c)
	if err != nil || (uid != 0 && uid != webUID) {
		json.NewEncoder(c).Encode(rpc.Response{Error: "not allowed", Status: 403})
		return
	}
	req, file, err := rpc.ReadRequestFile(c)
	if err != nil {
		json.NewEncoder(c).Encode(rpc.Response{Error: "bad request", Status: 400})
		return
	}
	if file != nil {
		defer file.Close()
	}
	if !rpc.Ops[req.Op] {
		json.NewEncoder(c).Encode(rpc.Response{Error: "unknown operation", Status: 404})
		return
	}
	if waiting.Load() && !lookOps[req.Op] {
		json.NewEncoder(c).Encode(rpc.Response{Error: update.TryLater, Status: http.StatusServiceUnavailable})
		return
	}
	if req.Op == "notFoundSet" { // the page itself stays out of the log
		log.Printf("%s: %s (%d bytes)", req.By, req.Op, len(req.Params["html"]))
	} else if req.Op == "certSet" { // and so does the DNS token
		log.Printf("%s: %s %s via %s", req.By, req.Op, req.Params["domain"], req.Params["provider"])
	} else if req.By != "live" { // the dashboard's live watchers read every second or so: not worth a line each
		log.Printf("%s: %s %v", req.By, req.Op, req.Params)
	}
	if req.Op == "deploy" {
		json.NewEncoder(c).Encode(DispatchDeploy(req, file))
		return
	}
	if rpc.NoTimeLimit[req.Op] {
		c.SetDeadline(time.Time{})
	}
	if rpc.Streams[req.Op] {
		c.SetDeadline(time.Time{}) // until the dashboard hangs up
		enc := json.NewEncoder(c)
		send := func(v any) error { c.SetWriteDeadline(time.Now().Add(30 * time.Second)); return enc.Encode(v) }
		var err error
		switch req.Op {
		case "linkLive":
			err = LinkLive(req.Params["server"], []byte(req.Params["sub"]), send)
		case "linkHold":
			err = HoldLink(req.Params["id"], send)
		default:
			err = FollowSiteLog(req.Params["app"], req.Params["site"], send)
		}
		if err != nil {
			send(map[string]string{"error": err.Error()})
		}
		return
	}
	json.NewEncoder(c).Encode(Dispatch(req))
}

func data(v any, err error) rpc.Response {
	if err != nil {
		return rpc.Response{Error: err.Error(), Status: 400}
	}
	b, _ := json.Marshal(v)
	return rpc.Response{OK: true, Data: b}
}

func command(cmd string, run func(h *Host) error) rpc.Response {
	var out bytes.Buffer
	h := New(&out)
	err := run(h)
	r := rpc.Response{OK: err == nil, Cmd: cmd, Out: out.String()}
	if err != nil {
		r.Code = 1
		if r.Out != "" {
			r.Out += "\n"
		}
		r.Out += err.Error()
	}
	return r
}

// Dispatch maps one helper request onto core. Every parameter is validated again here.
func Dispatch(req *rpc.Request) rpc.Response {
	p := req.Params
	if p == nil {
		p = map[string]string{}
	}
	h := New(&bytes.Buffer{})
	switch req.Op {
	case "overview":
		return data(h.Overview(), nil)
	case "domains":
		return data(h.Domains(), nil)
	case "createApp":
		// The dashboard shows the token on its own, with a copy button and the gh command, so the output
		// here is the rest of the instructions.
		var tok string
		r := command("nook-admin create "+p["name"], func(h *Host) error {
			h.By = req.By
			var err error
			tok, err = h.CreateToken(CreateOpts{Name: p["name"], Memory: p["memory"], CPU: p["cpu"], Tasks: p["tasks"], Repo: p["repo"]})
			return err
		})
		if r.OK {
			r.Out += InstructionsNoToken(p["name"], "")
			r.Data, _ = json.Marshal(map[string]string{"token": tok, "repo": AppRepo(p["name"])})
		}
		return r
	case "deleteApp":
		return command("nook-admin delete "+p["app"], func(h *Host) error { return h.Delete(p["app"], p["confirm"]) })
	case "syncApp":
		return command("nook-admin sync "+p["app"], func(h *Host) error { return h.CheckNow(p["app"]) })
	case "syncAll":
		return command("nook-admin sync --all", func(h *Host) error { return h.SyncAll() })
	case "reloadCaddy":
		return command("systemctl reload caddy", func(h *Host) error { return h.ReloadCaddy() })
	case "siteOp":
		return command(p["op"]+" "+p["app"]+"/"+p["site"], func(h *Host) error { return h.SiteOp(p["app"], p["site"], p["op"]) })
	case "siteLogs":
		return data(SiteLogs(p["app"], p["site"]))
	case "syncLog":
		out, err := SyncLog(p["app"])
		return data(map[string]string{"log": out}, err)
	case "envGet":
		scope, err := ParseScope(p["scope"])
		if err != nil {
			return data(nil, err)
		}
		v, err := EnvList(p["app"], scope)
		if err != nil {
			return data(nil, err)
		}
		view := EnvView{Vars: []EnvVar{}, Running: RunningSites(p["app"]), Affected: sitesUsing(p["app"], scope), Scope: scope.String(), Scopes: EnvScopes(p["app"]), Sites: SiteNames(p["app"])}
		for _, k := range v.Keys() {
			val, _ := v.Get(k)
			view.Vars = append(view.Vars, EnvVar{Key: k, Value: val})
		}
		if view.Running == nil {
			view.Running = []string{}
		}
		if view.Affected == nil {
			view.Affected = []string{}
		}
		return data(view, nil)
	case "envApply":
		scope, err := ParseScope(p["scope"])
		if err != nil {
			return data(nil, err)
		}
		return command("nook-admin env apply "+p["app"]+" --scope "+scope.String(), func(h *Host) error { return h.EnvApply(p["app"], scope, req.Set, req.Unset, true) })
	case "dnsPlan":
		if !names.Host(p["domain"]) || !names.App(p["app"]) {
			return data(nil, fmt.Errorf("not an app and domain: %q %q", p["app"], p["domain"]))
		}
		plan, err := PlanDNS(p["app"], p["domain"])
		return data(plan, err)
	case "dnsSet":
		if !names.Host(p["domain"]) || !names.App(p["app"]) {
			return data(nil, fmt.Errorf("not an app and domain: %q %q", p["app"], p["domain"]))
		}
		return command("nook-admin dns set "+p["app"]+" "+p["domain"], func(h *Host) error { return h.SetDNS(p["app"], p["domain"], p["shown"]) })
	case "grant":
		g := grants.Grant{App: p["app"], Kind: p["kind"], Name: p["name"], Ports: p["ports"]}
		verb := "add"
		if p["op"] == "remove" {
			verb = "rm"
		}
		cf := verb == "add" && p["cloudflare"] != "false" && HasCloudflareToken()
		return command("nook-admin grant "+verb+" "+g.String()+map[bool]string{true: " --no-cloudflare"}[verb == "add" && p["cloudflare"] == "false"], func(h *Host) error {
			if err := h.Grant(verb == "add", g); err != nil {
				return err
			}
			if cf {
				h.GrantThroughCloudflare(g)
			}
			return nil
		})
	case "setDefaultDomain":
		return command("nook-admin default-domain "+p["domain"], func(h *Host) error { return h.SetDefaultDomain(p["domain"]) })
	case "setDashboardHost":
		return command("nook-admin dashboard-host "+p["host"], func(h *Host) error {
			if err := h.SetDashboardHost(p["host"]); err != nil {
				return err
			}
			KickOwnDNS()
			return nil
		})
	case "notFoundGet":
		html, custom, err := notfound.Read()
		return data(NotFoundPage{HTML: html, Custom: custom, Max: notfound.Max}, err)
	case "notFoundSet":
		what := "write " + filepath.Join(notfound.Dir, "404.html")
		if strings.TrimSpace(p["html"]) == "" {
			what = "restore the default " + filepath.Join(notfound.Dir, "404.html")
		}
		return command(what, func(h *Host) error {
			if err := notfound.Write(p["html"]); err != nil {
				return err
			}
			h.say("Saved the 404 page; static sites without their own 404.html show it now.")
			return nil
		})
	case "setIPAccess":
		return command("nook-admin ip-access "+p["on"], func(h *Host) error { return h.SetIPAccess(p["on"] == "true") })
	case "updateCheck":
		if UpdateHooks.Check == nil {
			return data(nil, errors.New("updates aren't available"))
		}
		return data(UpdateHooks.Check())
	case "updateStatus":
		if UpdateHooks.Status == nil {
			return data(nil, errors.New("updates aren't available"))
		}
		return data(UpdateHooks.Status())
	case "updateJob":
		if UpdateHooks.Job == nil {
			return data(nil, errors.New("updates aren't available"))
		}
		return data(UpdateHooks.Job(), nil)
	case "instructions":
		if _, err := LookupApp(p["app"]); err != nil {
			return data(nil, err)
		}
		return data(InstructionsView{Text: InstructionsNoToken(p["app"], p["site"]), Repo: AppRepo(p["app"]), Sites: SiteNames(p["app"])}, nil)
	case "appDocs":
		return data(ReadAppDocs(p["app"]))
	case "setLogin":
		on := p["on"] == "true"
		return command("nook-admin login "+p["app"]+" "+map[bool]string{true: "on", false: "off"}[on], func(h *Host) error { return h.SetLogin(p["app"], on) })
	case "setPorts":
		ports, err := ParsePorts(p["ports"])
		if err != nil || len(ports) == 0 || len(ports) > 10 {
			return data(nil, fmt.Errorf("ports are like 25,465 or 3478/udp"))
		}
		verb := map[bool]string{true: "revoke", false: "grant"}[p["revoke"] == "true"]
		return command("nook-admin ports "+p["app"]+" "+verb+" "+joinPorts(ports, ","), func(h *Host) error { return h.GrantPorts(p["app"], ports, verb == "revoke") })
	case "setRepo":
		if _, err := LookupApp(p["app"]); err != nil {
			return data(nil, err)
		}
		if !repoRE.MatchString(p["repo"]) {
			return data(nil, fmt.Errorf("repo must look like owner/name"))
		}
		setAppRepo(p["app"], p["repo"])
		return data(struct{}{}, nil)
	case "store":
		return data(StoreOverview(p["refresh"] == "1"), nil)
	case "storeImage":
		t, b, err := StoreImage(p["catalog"], p["sha"])
		return data(StoreImageData{Type: t, Data: b}, err)
	case "certs":
		return data(Certs(), nil)
	case "directory":
		return data(Directory(), nil)
	case "directorySet":
		on := p["listed"] == "true"
		verb := map[bool]string{true: "add", false: "rm"}[on]
		return command("nook-admin directory "+verb+" "+p["host"], func(h *Host) error { return h.SetListed(p["host"], on) })
	case "certSet":
		return command("nook-admin certs set "+p["domain"]+" --provider "+p["provider"], func(h *Host) error { return h.SetWildcard(p["domain"], p["provider"], p["token"]) })
	case "certRemove":
		return command("nook-admin certs rm "+p["domain"], func(h *Host) error { return h.RemoveWildcard(p["domain"]) })
	case "caddyPlugin":
		return command("nook-admin certs plugin "+p["provider"], func(h *Host) error { return h.AddDNSPlugin(p["provider"]) })
	case "caddyUpgrade":
		return command("nook-admin certs upgrade-caddy", func(h *Host) error { return h.UpgradeCaddy() })
	case "headroom":
		if p["charts"] == "none" {
			return data(HeadroomStatus(), nil)
		}
		return data(Headroom(p["range"]), nil)
	case "setLimits":
		return command("nook-admin limits "+p["app"], func(h *Host) error { return h.SetLimits(p["app"], p["memory"], p["cpu"], p["tasks"]) })
	case "appDisk":
		d, err := MeasureAppDisk(p["app"])
		return data(d, err)
	case "backupStatus":
		return data(GetBackupStatus(), nil)
	case "backupSetup":
		var out bytes.Buffer
		pw, err := New(&out).SetBackup(BackupSetup{Repo: p["repo"], KeyID: p["key"], Secret: req.Set["secret"], Time: p["time"], Keep: p["keep"], Password: req.Set["password"]})
		return data(BackupSetupDone{Password: pw, Out: out.String()}, err)
	case "backupRun":
		// it runs on after this answers; the dashboard follows it in the status
		if err := startBackup("by hand"); err != nil {
			return data(nil, err)
		}
		return data(Started{Started: true}, nil)
	case "backupSnapshots":
		s, err := BackupSnapshots(p["app"], p["from"])
		return data(Snapshots{Snapshots: s}, err)
	case "backupRestore":
		return command("nook-admin backup restore "+p["app"]+" "+cmp.Or(p["snapshot"], "latest"), func(h *Host) error { return h.BackupRestoreApp(p["app"], p["snapshot"]) })
	case "backupSkip":
		on := p["skip"] == "true"
		return command("nook-admin backup skip "+p["app"]+" "+map[bool]string{true: "on", false: "off"}[on], func(h *Host) error { return h.SetBackupSkip(p["app"], on) })
	case "links":
		return data(GetLinks(), nil)
	case "linkCode":
		code, err := h.LinkCode(cmp.Or(p["kind"], LinkSame), p["role"], req.By)
		return data(LinkCodeMade{Code: code}, err)
	case "linkJoin":
		return command("nook-admin link join CODE", func(h *Host) error { _, err := h.LinkJoin(req.Secret, p["entity"]); return err })
	case "linkSign":
		h, err := LinkSign(p["server"], cmp.Or(p["method"], "GET"), p["path"])
		return data(h, err)
	case "linkPolicy":
		l, err := LinkPolicy(p["from"], p["by"], p["op"], p["detail"])
		if err != nil {
			return rpc.Response{Error: err.Error(), Status: 403}
		}
		return data(l, nil)
	case "linkAudit":
		return data(AuditEntries{Entries: LinkAudit(50, p["all"] == "true")}, nil)
	case "linkRemove":
		return command("nook-admin link remove "+p["id"], func(h *Host) error { return h.LinkRemove(p["id"], p["tell"] != "false") })
	case "linkHello":
		var other LinkSelf
		if err := json.Unmarshal([]byte(req.Set["body"]), &other); err != nil {
			return data(nil, errors.New("bad request"))
		}
		var admins map[string]string
		if err := json.Unmarshal([]byte(req.Set["admins"]), &admins); err != nil {
			return data(nil, errors.New("bad request"))
		}
		me, err := h.LinkHello(req.Secret, other, admins)
		if err != nil {
			return rpc.Response{Error: err.Error(), Status: 401}
		}
		return data(me, nil)
	case "linkServe":
		r := LinkServe(linkSigned(req))
		b, _ := json.Marshal(r)
		return rpc.Response{OK: true, Data: b}
	case "linksChanged":
		noticeLinks()
		return data(struct{}{}, nil)
	case "ownDNSKick":
		KickOwnDNS()
		return data(struct{}{}, nil)
	case "ownDNS":
		return data(OwnDNSView{On: OwnDNSOn(), Names: OwnDNSStatus()}, nil)
	case "ownDNSSet":
		return command("nook-admin own-dns "+map[bool]string{true: "on", false: "off"}[p["on"] == "true"], func(h *Host) error { return h.SetOwnDNS(p["on"] == "true") })
	case "linkCA":
		return data(LinkCAView{CA: LinkCA()}, nil)
	case "linkUpdate":
		l, err := LinkUpdate(linkSigned(req))
		if err != nil {
			return rpc.Response{Error: err.Error(), Status: LinkCheckStatus(err)}
		}
		return data(l, nil)
	case "linkCheck":
		l, err := LinkCheck(linkSigned(req))
		if err != nil {
			return rpc.Response{Error: err.Error(), Status: LinkCheckStatus(err)}
		}
		return data(l, nil)
	case "linkSend":
		out, err := LinkSend(p["server"], cmp.Or(p["method"], "POST"), p["path"], []byte(req.Set["body"]))
		if err != nil {
			st := 502
			if le, ok := err.(linkError); ok && le.status < 500 {
				st = le.status
			}
			return rpc.Response{Error: err.Error(), Status: st}
		}
		return rpc.Response{OK: true, Data: out}
	case "appMoveOut", "appMoveIn": // how older versions moved an app
		return data(nil, errors.New("this server moves apps in a newer way. Update nook on the server whose dashboard you're using, then try again"))
	case "appMoveStep":
		ask := AppMoveAsk{App: p["app"], ID: p["id"], Step: p["step"], Other: p["other"], Repo: p["repo"], By: req.By}
		if body := req.Set["bundle"]; body != "" {
			if err := json.Unmarshal([]byte(body), &ask.Bundle); err != nil {
				return data(nil, errors.New("bad bundle"))
			}
		}
		return data(newMoveHost().AppMoveStep(ask), nil)
	case "appMoveStart":
		job, err := StartAppMove(p["app"], p["from"], p["to"], req.By)
		return data(job, err)
	case "appMoves":
		return data(AppMoveJobList{Jobs: AppMoveJobs()}, nil)
	case "appMoveCallOff":
		return data(struct{}{}, CallOffAppMove(p["id"]))
	case "appMovePutAway":
		return data(struct{}{}, PutAwayAppMove(p["id"]))
	case "appMoveByHand":
		return command("nook-admin move-app "+p["do"]+" "+p["app"], func(h *Host) error { return h.AppMoveByHand(p["app"], p["do"], p["sure"] == "true") })
	case "serverScan":
		port, _ := strconv.Atoi(p["port"])
		keys, err := ScanHostKeys(SetupTarget{Host: p["host"], Port: port, User: p["user"]})
		return data(HostKeys{Keys: keys}, err)
	case "serverSetup":
		port, _ := strconv.Atoi(p["port"])
		err := New(io.Discard).SetupServer(SetupTarget{Host: p["host"], Port: port, User: p["user"]}, p["fingerprint"],
			SetupLogin{Password: req.Set["password"], Key: req.Set["key"]}, SetupSSH{PublicKey: p["publicKey"], NoPassword: p["noPassword"] == "true", KeepKey: p["keepKey"] == "true"},
			SetupThen{Move: p["move"] == "true", Address: p["address"], DNS: p["dns"] == "true", Link: p["link"] == "true", Own: p["own"] == "true"})
		return data(Started{Started: err == nil}, err)
	case "serverSetupInfo":
		d := config.LoadDashboard().Host
		return data(SetupInfo{Dashboard: d, Cloudflare: CloudflareSees(d)}, nil)
	case "serverSetupStatus":
		return data(SetupStatus{Job: ServerSetupStatus()}, nil)
	case "storeJobs":
		return data(StoreJobList{Jobs: StoreJobs()}, nil)
	case "storeInstall":
		from := ""
		if p["catalog"] != "" && p["catalog"] != OfficialCatalog {
			from = " --catalog " + p["catalog"]
		}
		return command("nook-admin store install "+p["id"]+from+" --app "+p["app"]+" --site "+p["site"], func(h *Host) error {
			h.By = req.By
			_, err := h.StoreInstall(InstallOpts{Catalog: p["catalog"], ID: p["id"], App: p["app"], Site: p["site"], Policy: p["policy"], Version: p["version"], Env: req.Set})
			return err
		})
	case "catalogAdd":
		s, err := AddCatalog(p["source"])
		if err != nil {
			return data(nil, err)
		}
		return data(CatalogAdded{ID: s.ID, Name: s.Name, Fingerprint: update.KeyFingerprint(s.Key)}, nil)
	case "catalogRemove":
		if err := RemoveCatalog(p["id"]); err != nil {
			return data(nil, err)
		}
		return data(struct{}{}, nil)
	case "storeUpdate":
		return command("nook-admin store update "+p["app"], func(h *Host) error { return h.StoreUpdate(p["app"], p["force"] == "true") })
	case "storeServerPackages":
		return command("nook-admin store packages "+p["app"], func(h *Host) error { return h.StoreServerPackages(p["app"]) })
	case "storePolicy":
		if err := StoreSetPolicy(p["app"], p["policy"]); err != nil {
			return data(nil, err)
		}
		return data(struct{}{}, nil)
	case "services":
		return data(ServicesOverview(), nil)
	case "bind":
		return command("nook-admin bind "+p["app"]+" "+p["interface"]+" "+p["provider"], func(h *Host) error {
			return h.Bind(p["app"], p["interface"], p["provider"], req.Set)
		})
	case "migrate":
		if err := StartMigrate(p["app"], p["interface"], p["provider"]); err != nil {
			return data(nil, err)
		}
		return data(Started{Started: true}, nil)
	case "migrateCallOff":
		return data(struct{}{}, CallOffMigrate(p["app"]))
	case "unbind":
		return command("nook-admin unbind "+p["app"]+" "+p["interface"], func(h *Host) error { return h.Unbind(p["app"], p["interface"]) })
	case "tokenApp":
		return tokenApp(req)
	case "pairStep": // a new server moving this one onto itself (pair.go); the pairing code is the secret
		var out bytes.Buffer
		v, err := New(&out).PairStep(req.Secret, p["step"])
		if err != nil {
			return rpc.Response{Error: err.Error(), Status: 403, Out: out.String()}
		}
		return data(v, nil)
	case "moveResume":
		return command("nook-admin move resume", func(h *Host) error { return h.MoveResume(p["otherServerIsOff"] == "true") })
	case "ciEnv":
		return ciEnv(req)
	case "undeploy":
		return undeploy(req)
	case "tokenList":
		if _, err := LookupApp(p["app"]); err != nil {
			return data(nil, err)
		}
		return data(TokenListView{Tokens: TokenList(p["app"]), Base: DeployBase(config.Load())}, nil)
	case "tokenCreate":
		tok, info, err := TokenCreate(p["app"], p["label"], req.By)
		if err != nil {
			return data(nil, err)
		}
		log.Printf("%s: created deploy token %s for %s", req.By, info.ID, p["app"])
		return data(TokenMade{Token: tok, Info: info}, nil)
	case "tokenRevoke":
		if err := TokenRevoke(p["app"], p["id"]); err != nil {
			return data(nil, err)
		}
		log.Printf("%s: revoked deploy token %s of %s", req.By, p["id"], p["app"])
		return data(struct{}{}, nil)
	case "appTokens":
		return data(appTokensView(tokenUserOf(req)))
	case "appTokenCreate":
		secret, info, err := appTokenCreate(tokenUserOf(req), AppTokenRequest{App: p["app"], Site: p["site"], Label: p["label"], For: p["for"], Scopes: strings.Fields(p["scopes"])})
		if err != nil {
			return data(nil, err)
		}
		log.Printf("%s: created app token %s for %s on %s/%s: %s", req.By, info.ID, info.For, info.App, info.Site, strings.Join(info.Scopes, " "))
		return data(AppTokenMade{Token: secret, Info: info}, nil)
	case "appTokenRevoke":
		revoked, err := appTokenRevoke(tokenUserOf(req), p["id"])
		if err != nil {
			return data(nil, err)
		}
		log.Printf("%s: revoked app token %s of %s/%s", req.By, revoked.ID, revoked.App, revoked.Site)
		return data(struct{}{}, nil)
	case "nameRelease":
		if err := releaseName(p["name"]); err != nil {
			return data(nil, err)
		}
		log.Printf("%s: released the name %s", req.By, p["name"])
		return data(struct{}{}, nil)
	case "appTokenCheck":
		return appTokenCheck(req)
	case "systemStatus":
		return data(ReadSystemStatus(), nil)
	case "systemCheck":
		return command("nook-admin system check", func(h *Host) error { _, err := h.SystemCheck(false); return err })
	case "systemUpdate":
		sec := p["security"] == "true"
		return command("nook-admin system update"+map[bool]string{true: " --security", false: ""}[sec], func(h *Host) error { _, err := h.SystemUpdate(sec); return err })
	case "systemAuto":
		on := p["on"] == "true"
		return command("nook-admin system auto "+map[bool]string{true: "on", false: "off"}[on], func(h *Host) error {
			h.say("automatic security updates %s", map[bool]string{true: "on", false: "off"}[on])
			return SetSystemAuto(on)
		})
	case "systemRestart":
		if p["confirm"] != "restart" {
			return data(nil, errors.New("confirm the restart"))
		}
		log.Printf("%s: restarting the server", req.By)
		return command("nook-admin system restart", func(h *Host) error { h.say("restarting the server in 5 seconds"); return SystemRestart() })
	case "updateNow":
		if UpdateHooks.Now == nil {
			return data(nil, errors.New("updates aren't available"))
		}
		var out bytes.Buffer
		err := UpdateHooks.Now(&out)
		r := rpc.Response{OK: err == nil, Cmd: "nook-admin update", Out: out.String()}
		if err != nil {
			r.Code, r.Out = 1, r.Out+err.Error()
		}
		return r
	}
	_ = h
	return rpc.Response{Error: "unknown operation", Status: 404}
}

// linkSigned is a signed request as the dashboard passes it: the headers in Params, the body in Set (kept out of
// the log, since a forwarded request can carry secrets).
func linkSigned(req *rpc.Request) LinkSigned {
	p := req.Params
	return LinkSigned{From: p["from"], Time: p["time"], Signature: p["signature"], Method: p["method"], Path: p["path"], Nonce: p["nonce"], Body: []byte(req.Set["body"])}
}

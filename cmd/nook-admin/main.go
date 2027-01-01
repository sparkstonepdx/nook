// nook-admin: the root-only side of nook. App users can't run it.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/dashboard"
	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/core"
	"github.com/sparkstonepdx/nook/internal/install"
	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/update"
	"github.com/sparkstonepdx/nook/internal/web"
)

var version = "dev"

const usage = `nook-admin: run apps and static sites on this server.  (root)

  nook-admin install [--domain D] [--ip IP]     set up or upgrade this box
  nook-admin create NAME [--memory 256M] [--cpu 50%] [--tasks 256] [--repo owner/name]
  nook-admin delete NAME                         asks you to type the name
  nook-admin limits NAME [--memory 512M] [--cpu 100%] [--tasks 256]   change an app's limits (no restart)
  nook-admin certs [list] | set DOMAIN [--provider cloudflare] (token on stdin) | rm DOMAIN
  nook-admin certs plugin PROVIDER | upgrade-caddy   add a DNS plugin to Caddy (and hold it) / upgrade Caddy keeping plugins
  nook-admin headroom [24h|7d|30d]               how full this server is, and what to add
  nook-admin backup [status|setup|run|snapshots [APP]|restore APP [SNAPSHOT]|skip APP on|off]
                                                 backups to an S3-compatible bucket (restic)
  nook-admin login NAME [on|off]                 put an app's sites behind the dashboard login (or show it)
  nook-admin ports NAME [grant|revoke 25,993]    let an app listen on public ports itself, like mail (or list them); 3478/udp for UDP
  nook-admin system [check|update [--security]|auto on|off|restart]   the server's own packages and restarts
  nook-admin directory [add|rm HOST]              sites listed in the public directory (GET /api/v1/directory)
  nook-admin sync NAME | --all                   rebuild routes and services (runs on its own after deploys)
  nook-admin grant list [APP]
  nook-admin grant add|rm APP domain|sub|host NAME
  nook-admin grant add|rm APP port-domain|port-host NAME PORTS   its own public ports, for a domain or at a hostname
  nook-admin env list NAME [--values]
  nook-admin env set NAME KEY [KEY ...]          prompts for each value (stays out of shell history)
  nook-admin env set NAME KEY=value ...
  nook-admin env unset NAME KEY ...
      add --site SITE (one site) or --previews SITE (that site's PR previews); default: the whole app
  nook-admin invite                              one-time dashboard login link
  nook-admin update [--check]                    install the latest signed release
  nook-admin instructions APP [--site S] [--repo OWNER/NAME] [--new-token]   how to deploy to APP, any time
  nook-admin token create APP [--label L]        a deploy token (shown once) for the deploy API
  nook-admin token list [APP] | rm APP ID
  nook-admin store [list] | install ID [--app NAME] [--site S] [--policy P] [--env K=V ...]
  nook-admin store update APP [--force] | policy APP off|notify|patch|minor|all | check
  nook-admin services [list]
  nook-admin bind APP SERVICE [--provider ID] [--as NAME=NEWNAME ...]   e.g. bind blog postgres
  nook-admin unbind APP SERVICE                  (a database is kept)
  nook-admin dns plan APP NAME                   the records its port grant on NAME needs, and what setting them would replace
  nook-admin dns set APP NAME [--plan ID]        set them through the saved Cloudflare token (replacing any needs the plan's ID)
  nook-admin dashboard-host HOST   the dashboard's address
  nook-admin own-dns [on|off]      add records through Cloudflare for this server's names that don't point here
  nook-admin link [list|code [--manage ROLE]|join CODE [CLIENT]|remove ID|audit]  linked and managed servers (#111)
  nook-admin migrate APP SERVICE TO              move it to another provider with its data (postgres-17)
  nook-admin migrate call-off APP                stop that, and start the app on the data it had
  nook-admin move-app [list|call-off APP]        apps moving to a linked server (start a move on the app's page)
  nook-admin move-app start APP [--not-running-there] | remove APP --runs-there
                                                 finish such a move by hand on this server, if the other can't
  nook-admin firewall                            reload the rules that keep apps off each other's ports
  nook-admin version

Internal: helper (root API for the dashboard), web (the dashboard; runs as nook-web)
`

func die(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// runsDuringUpdate is whether a command goes ahead while a new version of nook is being tried: what the update itself
// runs, and what changes nothing that matters to it. The firewall has to: as the server starts, apps wait for it, and
// the update waits for them.
func runsDuringUpdate(cmd string, args []string) bool {
	switch cmd {
	case "version", "install", "helper", "web", "firewall":
		return true
	case "update":
		return len(args) == 1 && args[0] == "finish"
	}
	return false
}

func needRoot() {
	if os.Geteuid() != 0 {
		die(fmt.Errorf("run as root"))
	}
}

func main() {
	update.Version = version
	core.UpdateHooks.Status = update.CurrentStatus
	core.UpdateHooks.Now = func(out *bytes.Buffer) error {
		var backup func() error
		if core.LoadBackupConfig().Configured() {
			backup = func() error { return core.New(out).BackupRun("before update") }
		}
		return update.Apply(out, false, backup)
	}
	core.UpdateHooks.Job = func() any { return map[string]any{"job": update.CurrentJob()} }
	core.UpdateHooks.Notify = update.Notify
	core.UpdateHooks.Check = func() (any, error) {
		update.Check(io.Discard, false) // the error is recorded in the status
		return update.CurrentStatus()
	}
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	h := core.New(os.Stdout)
	h.By = core.MadeOnServer
	if !runsDuringUpdate(cmd, args) && os.Geteuid() == 0 && update.Trying() {
		fmt.Fprintln(os.Stderr, "waiting for nook's update to finish")
		update.Settled()
	}
	switch cmd {
	case "version":
		fmt.Println(version)
	case "install":
		needRoot()
		fs := flag.NewFlagSet("install", flag.ExitOnError)
		domain := fs.String("domain", "", "default domain")
		ip := fs.String("ip", "", "server's public IP")
		upgrade := fs.Bool("upgrade", false, "")
		noApt := fs.Bool("no-apt", false, "don't apt-get install missing packages")
		fs.Parse(args)
		die(install.Run(install.Opts{BaseDomain: *domain, SSHHost: *ip, Upgrade: *upgrade, NoApt: *noApt, Out: os.Stdout}))
		update.SetupWorked()
	case "create":
		needRoot()
		if len(args) < 1 {
			die(fmt.Errorf("usage: nook-admin create NAME [--memory 256M] [--cpu 50%%] [--tasks 256] [--repo owner/name]"))
		}
		fs := flag.NewFlagSet("create", flag.ExitOnError)
		mem := fs.String("memory", "", "")
		cpu := fs.String("cpu", "", "")
		tasks := fs.String("tasks", "", "")
		repo := fs.String("repo", "", "")
		fs.Parse(args[1:])
		out, err := h.Create(core.CreateOpts{Name: args[0], Memory: *mem, CPU: *cpu, Tasks: *tasks, Repo: *repo})
		die(err)
		fmt.Print(out)
	case "delete":
		needRoot()
		if len(args) != 1 {
			die(fmt.Errorf("usage: nook-admin delete NAME"))
		}
		fmt.Printf("This deletes /srv/nook/%s and everything in it. Type the app name to confirm: ", args[0])
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		die(h.Delete(args[0], strings.TrimSpace(line)))
	case "sync":
		needRoot()
		if len(args) == 1 && args[0] == "--all" {
			die(h.SyncAll())
		} else if len(args) == 1 {
			die(h.Sync(args[0]))
		} else {
			die(fmt.Errorf("usage: nook-admin sync NAME | --all"))
		}
	case "grant":
		needRoot()
		grantCmd(h, args)
	case "env":
		needRoot()
		envCmd(h, args)
	case "token":
		needRoot()
		tokenCmd(args)
	case "limits":
		needRoot()
		if len(args) < 2 {
			die(fmt.Errorf("usage: nook-admin limits NAME [--memory 512M] [--cpu 100%%] [--tasks 256]"))
		}
		var mem, cpu, tasks string
		for i := 2; i+1 < len(args); i += 2 {
			switch args[i] {
			case "--memory":
				mem = args[i+1]
			case "--cpu":
				cpu = args[i+1]
			case "--tasks":
				tasks = args[i+1]
			default:
				die(fmt.Errorf("unknown option %s", args[i]))
			}
		}
		die(h.SetLimits(args[1], mem, cpu, tasks))
	case "certs":
		needRoot()
		certsCmd(h, args)
	case "headroom":
		needRoot()
		headroomCmd(args)
	case "backup":
		needRoot()
		backupCmd(h, args)
	case "login":
		needRoot()
		loginCmd(h, args)
	case "ports":
		needRoot()
		portsCmd(h, args)
	case "system":
		needRoot()
		systemCmd(h, args)
	case "directory":
		needRoot()
		directoryCmd(h, args)
	case "instructions":
		needRoot()
		instructionsCmd(args)
	case "bind":
		needRoot()
		bindCmd(h, args)
	case "store":
		needRoot()
		storeCmd(h, args)
	case "unbind":
		needRoot()
		if len(args) != 2 {
			die(fmt.Errorf("usage: nook-admin unbind APP SERVICE"))
		}
		die(h.Unbind(args[0], args[1]))
	case "services":
		needRoot()
		servicesCmd(h, args)
	case "dns":
		needRoot()
		switch {
		case len(args) == 3 && args[0] == "plan":
			plan, err := core.PlanDNS(args[1], args[2])
			if err != nil {
				die(err)
			}
			for _, c := range plan.Changes {
				fmt.Printf("%-8s %-5s %s  %s\n", c.Action, c.Type, c.Name, c.Value)
				for _, o := range c.Old {
					fmt.Printf("         was   %s\n", o)
				}
			}
			fmt.Printf("\nTo do this: nook-admin dns set %s %s --plan %s\n", args[1], args[2], plan.Version)
		case len(args) == 3 && args[0] == "set":
			die(h.SetDNS(args[1], args[2], ""))
		case len(args) == 5 && args[0] == "set" && args[3] == "--plan":
			die(h.SetDNS(args[1], args[2], args[4]))
		default:
			die(fmt.Errorf("usage: nook-admin dns plan APP NAME, then nook-admin dns set APP NAME --plan ID   (NAME: one of its port-domain or port-host grants)"))
		}
	case "migrate":
		needRoot()
		if len(args) == 2 && args[0] == "call-off" {
			askHelper("migrateCallOff", map[string]string{"app": args[1]})
			return
		}
		if len(args) != 3 {
			die(fmt.Errorf("usage: nook-admin migrate APP SERVICE TO  (like: nook-admin migrate shop postgres postgres-17)  | migrate call-off APP"))
		}
		askHelper("migrate", map[string]string{"app": args[0], "interface": args[1], "provider": args[2]})
		fmt.Printf("nook is moving %s's data. It goes on if you stop this command; to call it off, run nook-admin migrate call-off %s\n", args[0], args[0])
		out, err := core.AwaitMigrate(args[0])
		fmt.Print(out)
		die(err)
	case "move-app":
		needRoot()
		moveAppCmd(args)
	case "invite":
		needRoot()
		store, err := web.OpenStore(config.WebStateDir)
		die(err)
		if wu, err := user.Lookup(config.WebUser); err == nil {
			uid, _ := strconv.Atoi(wu.Uid)
			gid, _ := strconv.Atoi(wu.Gid)
			os.Chown(config.WebStateDir+"/secret", uid, gid)
		}
		s, d := config.Load(), config.LoadDashboard()
		tok := store.MakeInvite("")
		if d.Host != "" {
			fmt.Printf("https://%s/invite?t=%s\n", d.Host, tok)
		}
		if d.IPAccess {
			fmt.Printf("https://%s:%s/invite?t=%s   (self-signed; accept the warning)\n", s.SSHHost, d.IPPort, tok)
		}
	case "update":
		needRoot()
		if len(args) == 1 && args[0] == "finish" { // the update's own last steps (nook-update-finish)
			die(update.Finish(os.Stdout))
			return
		}
		check, notify := false, false
		for _, a := range args {
			check = check || a == "--check"
			notify = notify || a == "--notify"
		}
		if check {
			if err := core.RestartStale(os.Stdout, true); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
			_, err := update.Check(os.Stdout, notify)
			// the server's own packages: what's waiting, and the security fixes if they install by themselves
			s, serr := h.SystemCheck(true)
			if serr != nil {
				fmt.Fprintln(os.Stderr, serr)
			}
			if notify {
				core.NotifySystem(s)
			}
			die(err)
			return
		}
		die(update.Apply(os.Stdout, false, nil))
	case "move":
		needRoot()
		switch {
		case len(args) == 1 && args[0] == "code":
			code, err := h.PairCode()
			die(err)
			fmt.Printf("On the new server (a fresh install), run within 24 hours:\n\n  nook-admin move from %s\n\nIt stops this server's apps, takes a last backup and restores it there. Keep the code private: it hands over the backups' password.\n", code)
		case len(args) == 2 && args[0] == "from":
			die(h.MoveFrom(args[1]))
		case len(args) == 1 && args[0] == "resume":
			die(h.MoveResume(false))
		case len(args) == 2 && args[0] == "resume" && args[1] == "--other-server-is-off":
			die(h.MoveResume(true))
		default:
			die(fmt.Errorf("usage: nook-admin move code | move from CODE | move resume [--other-server-is-off]"))
		}
	case "own-dns":
		needRoot()
		if len(args) == 1 && (args[0] == "on" || args[0] == "off") {
			die(h.SetOwnDNS(args[0] == "on"))
		} else if len(args) != 0 {
			die(fmt.Errorf("usage: nook-admin own-dns [on|off]"))
		}
		fmt.Printf("own records: %s\n", map[bool]string{true: "on", false: "off"}[core.OwnDNSOn()])
		for _, n := range core.OwnDNSStatus() {
			fmt.Printf("  %-40s %-9s %s\n", n.Name, n.State, n.Detail)
		}
	case "dashboard-host":
		needRoot()
		if len(args) != 1 {
			die(fmt.Errorf("usage: nook-admin dashboard-host HOST   (\"\" to clear)"))
		}
		die(h.SetDashboardHost(args[0]))
		if args[0] != "" {
			fmt.Printf("The dashboard is at https://%s once its certificate comes (its DNS has to point here).\n", strings.ToLower(strings.TrimSpace(args[0])))
		}
		if len(core.GetLinks().Links) > 0 {
			fmt.Println("nook tells your linked servers the new address as soon as it answers there.")
		}
	case "link":
		needRoot()
		switch {
		case len(args) == 0 || args[0] == "list":
			i := core.GetLinks()
			if len(i.Links) == 0 {
				fmt.Println("no linked servers")
			}
			for _, l := range i.Links {
				seen := "never"
				if l.Seen > 0 {
					seen = time.Unix(l.Seen, 0).Format(time.DateTime)
				}
				fmt.Printf("%s  %s  %s %s %s  last heard from %s\n", l.ID, l.Name, l.Kind, l.Role, l.Entity, seen)
			}
		case args[0] == "code":
			kind, role := core.LinkSame, ""
			if len(args) == 3 && args[1] == "--manage" {
				kind, role = core.LinkManaged, args[2]
			} else if len(args) != 1 {
				die(fmt.Errorf("usage: nook-admin link code [--manage operator|admin]"))
			}
			code, err := h.LinkCode(kind, role, core.MadeOnServer)
			die(err)
			fmt.Printf("On the other server, within 24 hours: Server page, Linked servers, Link, and paste\n\n  %s\n\nor run nook-admin link join CODE there. Keep it private: whoever has it can act on this server.\n", code)
		case (len(args) == 2 || len(args) == 3) && args[0] == "join":
			entity := ""
			if len(args) == 3 {
				entity = args[2]
			}
			_, err := h.LinkJoin(args[1], entity)
			die(err)
		case args[0] == "audit":
			for _, e := range core.LinkAudit(200, true) {
				ok := "ran"
				if !e.Allowed {
					ok = "refused"
				}
				fmt.Printf("%s  %s  %s  %s %s  %s\n", time.Unix(e.Time, 0).Format(time.DateTime), e.Server, e.By, ok, e.Op, e.Detail)
			}
		case len(args) == 2 && (args[0] == "remove" || args[0] == "revoke"):
			die(h.LinkRemove(args[1], true))
		default:
			die(fmt.Errorf("usage: nook-admin link [list] | link code [--manage operator|admin] | link join CODE [CLIENT] | link remove ID | link audit"))
		}
	case "helper":
		needRoot()
		log.SetFlags(0)
		update.Resume(log.Writer())
		die(core.ServeHelper())
	case "web":
		serveWeb()
	case "admin-caddy":
		needRoot()
		die(h.AdminCaddy())
	case "firewall":
		needRoot()
		if len(args) == 1 && args[0] == "--if-changed" {
			die(core.FirewallIfChanged())
			return
		}
		die(core.Firewall())
	default:
		fmt.Print(usage)
		os.Exit(2)
	}
}

// askHelper has the running helper do it: a move goes on there when this command ends.
func askHelper(op string, params map[string]string) *rpc.Response {
	resp, err := rpc.Call(config.HelperSocket, rpc.Request{Op: op, By: core.MadeOnServer, Params: params}, 10*time.Minute)
	die(err)
	if resp.Error != "" {
		die(errors.New(resp.Error))
	}
	return resp
}

func moveAppCmd(args []string) {
	byHand := func(sure bool) {
		resp := askHelper("appMoveByHand", map[string]string{"app": args[1], "do": args[0], "sure": strconv.FormatBool(sure)})
		fmt.Println(strings.TrimSpace(resp.Out))
		if !resp.OK {
			os.Exit(1)
		}
	}
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "list":
		for _, job := range core.AppMoveJobs() {
			fmt.Printf("%s  from %s to %s  %s  %s\n", job.App, job.FromName, job.ToName, job.State, cmp.Or(job.Problem, job.Kept, job.Why))
		}
	case len(args) == 2 && args[0] == "call-off":
		for _, job := range core.AppMoveJobs() {
			if job.App == args[1] && !job.State.Ended() {
				askHelper("appMoveCallOff", map[string]string{"id": job.ID})
				return
			}
		}
		die(fmt.Errorf("this server isn't moving %s. If the move was started on another server's dashboard, call it off there", args[1]))
	case len(args) == 2 && args[0] == "start":
		byHand(false)
	case len(args) == 3 && args[0] == "start" && args[2] == "--not-running-there":
		byHand(true)
	case len(args) == 2 && args[0] == "remove":
		byHand(false)
	case len(args) == 3 && args[0] == "remove" && args[2] == "--runs-there":
		byHand(true)
	default:
		die(fmt.Errorf("usage: nook-admin move-app [list] | call-off APP | start APP [--not-running-there] | remove APP --runs-there"))
	}
}

func serveWeb() {
	if os.Geteuid() == 0 {
		die(fmt.Errorf("the dashboard runs as %s, not root (systemctl start nook-web)", config.WebUser))
	}
	ui, err := fs.Sub(dashboard.Public, "public")
	die(err)
	store, err := web.OpenStore(config.WebStateDir)
	die(err)
	ws := &web.Server{Store: store, Socket: config.HelperSocket, UI: ui, Version: version}
	go ws.RunUserSync()
	srv := &http.Server{
		Handler:           ws,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      11 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
	}
	// The listening socket comes from nook-web.socket (systemd socket activation): a unix socket only root and
	// Caddy can open, so apps on this box can't reach the dashboard directly or forge X-Forwarded-For.
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		die(fmt.Errorf("start the dashboard with systemctl start nook-web (it needs the socket from nook-web.socket)"))
	}
	ln, err := net.FileListener(os.NewFile(3, "nook-web.sock"))
	die(err)
	log.Printf("dashboard on %s", config.WebSocket)
	syscall.Umask(0o077)
	die(srv.Serve(ln))
}

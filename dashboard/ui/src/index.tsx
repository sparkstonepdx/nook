import { render } from "solid-js/web";
import { Router, Route, Navigate, useLocation, useNavigate } from "@solidjs/router";
import { Show, createEffect, onMount, type ParentProps } from "solid-js";
import "@sparkstone/css";
import "./tokens.css";
import "./app.css";
import { admin, loadSession, onServer, server, user } from "./api";
import { Nav, Notices, ReloadBanner, ResultSheet, UpdateBanner, UpdateFooter, sayIfUpdated, useUpdate } from "./components";
import { setupInstall } from "./install";
import { keepConnected } from "./live";
import { Docs, otherPage } from "./laterpages";
import { watchSheetHistory } from "./sheet-history";
import { watchForUpdates } from "./update";
import Login from "./pages/Login";
import Invite from "./pages/Invite";
import Apps from "./pages/Apps";

const AppPage = otherPage("AppPage");
const AppDomains = otherPage("AppDomains");
const AppServices = otherPage("AppServices");
const Logs = otherPage("Logs");
const Domains = otherPage("Domains");
const Services = otherPage("Services");
const Certificates = otherPage("Certificates");
const NotFound = otherPage("NotFound");
const Server = otherPage("Server");
const Store = otherPage("Store");
const Users = otherPage("Users");
const Tokens = otherPage("Tokens");
const Backups = otherPage("Backups");
const Env = otherPage("Env");
const Deploy = otherPage("Deploy");
const MemberHome = otherPage("MemberHome");

function Shell(props: ParentProps) {
  onMount(loadSession);
  // links inside the dashboard are plain paths: keep the server being acted on in the address after each one
  const loc = useLocation();
  const navigate = useNavigate();
  createEffect(() => {
    if (server && new URLSearchParams(loc.search).get("server") !== server) navigate(onServer(loc.pathname + loc.search + loc.hash), { replace: true });
  });
  return <>{props.children}<ResultSheet /><Notices /></>;
}

// the one page of an app that people without the dashboard can open too
const APP_DOCS = /^\/apps\/[^/]+\/docs\/?$/;

// every page notices at once when its login ends (it ran out, or was taken away), and goes to the login page
function StayConnected() {
  keepConnected();
  return null;
}

// Pages that need a login. MemberHome loads later, and needs an element of its own to load into: straight under the
// root, Solid loses its place and the page stays blank.
function Authed(props: ParentProps) {
  const loc = useLocation();
  return (
    <Show when={user() !== undefined}>
      <Show when={user()} fallback={<Navigate href={`/login?next=${encodeURIComponent(location.pathname + location.search)}`} />}>
        <StayConnected />
        <Show when={admin()} fallback={<Show when={APP_DOCS.test(loc.pathname)} fallback={<div><MemberHome /></div>}><main class="container page">{props.children}</main></Show>}>
          <Nav />
          <Page>{props.children}</Page>
        </Show>
      </Show>
    </Show>
  );
}

function Page(props: ParentProps) {
  const { s, mutate } = useUpdate();
  return (
    <div class="dock-space">
      <main class="container page"><ReloadBanner /><UpdateBanner s={s} />{props.children}</main>
      <UpdateFooter s={s} mutate={mutate} />
    </div>
  );
}

setupInstall();
watchForUpdates();
sayIfUpdated();

render(() => (
  <Router root={Shell}>
    <Route path="/login" component={Login} />
    <Route path="/invite" component={Invite} />
    <Route path="/" component={Authed}>
      <Route path="/" component={Apps} />
      <Route path="/apps/:app" component={AppPage} />
      <Route path="/apps/:app/domains" component={AppDomains} />
      <Route path="/apps/:app/services" component={AppServices} />
      <Route path="/apps/:app/sites/:site/logs" component={Logs} />
      <Route path="/apps/:app/sync-log" component={Logs} />
      <Route path="/apps/:app/env" component={Env} />
      <Route path="/apps/:app/deploy" component={Deploy} />
      <Route path="/apps/:app/docs" component={Docs} />
      <Route path="/server" component={Server} />
      <Route path="/domains" component={Domains} />
      <Route path="/certificates" component={Certificates} />
      <Route path="/not-found" component={NotFound} />
      <Route path="/services" component={Services} />
      <Route path="/store" component={Store} />
      <Route path="/store/install" component={Store} />
      <Route path="/store/catalogs" component={Store} />
      <Route path="/store/apps/:catalog/:id" component={Store} />
      <Route path="/users" component={Users} />
      <Route path="/tokens" component={Tokens} />
      <Route path="/backups" component={Backups} />
    </Route>
  </Router>
), document.getElementById("root")!);
watchSheetHistory();

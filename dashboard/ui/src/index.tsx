import { render } from "@solidjs/web";
import { createRouter, useLocation, useNavigate } from "@solidjs/router";
import { Loading, Show, createEffect, onSettled, type ParentProps } from "solid-js";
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
  onSettled(() => { void loadSession(); });
  // links inside the dashboard are plain paths: keep the server being acted on in the address after each one
  const loc = useLocation();
  const navigate = useNavigate();
  createEffect(() => ({ search: loc.search, path: loc.pathname + loc.search + loc.hash }), ({ search, path }) => {
    if (server && new URLSearchParams(search).get("server") !== server) navigate(onServer(path), { replace: true });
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

// back here after logging in
function ToLogin() {
  useNavigate()(`/login?next=${encodeURIComponent(location.pathname + location.search)}`, { replace: true });
  return null;
}

// Pages that need a login. Most load apart from this file, so the bars stay up while one does.
function Authed(props: ParentProps) {
  const loc = useLocation();
  return (
    <Show when={user() !== undefined}>
      <Show when={user()} fallback={<ToLogin />}>
        <StayConnected />
        <Show when={admin()} fallback={<Show when={APP_DOCS.test(loc.pathname)} fallback={<Loading><MemberHome /></Loading>}><main class="container page"><Loading>{props.children}</Loading></main></Show>}>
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
      <main class="container page"><ReloadBanner /><UpdateBanner s={s} /><Loading>{props.children}</Loading></main>
      <UpdateFooter s={s} mutate={mutate} />
    </div>
  );
}

setupInstall();
watchForUpdates();
sayIfUpdated();

const Dashboard = createRouter({
  routes: [
    { path: "/login", component: Login },
    { path: "/invite", component: Invite },
    {
      path: "/",
      component: Authed,
      children: [
        { path: "/", component: Apps },
        { path: "/apps/:app", component: AppPage },
        { path: "/apps/:app/domains", component: AppDomains },
        { path: "/apps/:app/services", component: AppServices },
        { path: "/apps/:app/sites/:site/logs", component: Logs },
        { path: "/apps/:app/sync-log", component: Logs },
        { path: "/apps/:app/env", component: Env },
        { path: "/apps/:app/deploy", component: Deploy },
        { path: "/apps/:app/docs", component: Docs },
        { path: "/server", component: Server },
        { path: "/domains", component: Domains },
        { path: "/certificates", component: Certificates },
        { path: "/not-found", component: NotFound },
        { path: "/services", component: Services },
        { path: "/store", component: Store },
        { path: "/store/install", component: Store },
        { path: "/store/catalogs", component: Store },
        { path: "/store/apps/:catalog/:id", component: Store },
        { path: "/users", component: Users },
        { path: "/tokens", component: Tokens },
        { path: "/backups", component: Backups },
      ],
    },
  ],
});

render(() => <Dashboard>{(props) => <Shell>{props.children}</Shell>}</Dashboard>, document.getElementById("root")!);
watchSheetHistory();

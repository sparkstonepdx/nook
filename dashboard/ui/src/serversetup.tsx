import { For, Show, createEffect, createSignal } from "solid-js";
import { createResource } from "./resource";
import { api } from "./api";
import { ConfirmStrip, Field, Sheet, StatusBadge } from "./components";
import { ago } from "./format";
import { newHostCheck, nextHostCheck, type HostCheckEvent, type HostKey } from "./host-check";
import { live } from "./live";
import { links, refetchLinks } from "./links";

type Job = {
  host: string; port: number; user: string; move: boolean; ssh?: { publicKey?: string; noPassword?: boolean; keepKey?: boolean }; fingerprint: string; step: string; log: string[];
  started: string; updated: string; done?: boolean; error?: string; invite?: string; address?: string; dns?: boolean; link?: boolean; own?: boolean; linked?: boolean;
};

const steps = (move: boolean, ssh?: Job["ssh"], j?: Pick<Job, "address" | "link" | "dns" | "own">) => [
  ["connect", "Log in and add this server's key"],
  ["check", "Check it's Debian"],
  ["install", "Install nook"],
  ...(ssh?.publicKey || ssh?.noPassword ? [["secure", [ssh.publicKey && "Add your key", ssh.noPassword && "turn password logins off"].filter(Boolean).join(", ")]] : []),
  ...(move ? [["move", "Move every app there"]] : []),
  ...(j?.address ? [["address", `Set its address: ${j.address}${j.dns ? (j.own ? " (its records added first)" : " (its record added first)") : ""}`]] : []),
  ...(j?.link ? [["link", j.address ? "Wait for its certificate, then link it with this server" : "Link it with this server at its IP address"]] : []),
  ...(j?.own ? [["own", `Give it its own domain: *.${j.address}`]] : []),
  ["finish", ssh?.keepKey ? "Keep this server's key there" : "Take this server's key back out"],
] as const;

const order = ["scan", "connect", "check", "install", "secure", "move", "address", "link", "own", "finish"];

// The Servers part of the Server page: set a fresh VPS up from here over SSH, and the last setup's state.
export function ServerSetup() {
  const l = live<{ job: Job | null }>("setup", undefined, { server: "" });
  const job = () => l.data()?.job ?? null;
  const refetch = l.poke;
  const [open, setOpen] = createSignal(false);
  const running = () => !!job() && !job()!.done;
  return (
    <div class="stack">
      <ul class="list">
        <Show when={job()} fallback={
          <li class="row">
            <span class="row-main"><span>Set up a new server</span><small>Rent a server with Debian on it and nook installs itself there. It can also move everything from this server to it.</small></span>
            <span class="row-end"><button class="btn btn-secondary btn-sm" onClick={() => setOpen(true)}>Set up</button></span>
          </li>
        }>
          {(j) => (
            <li class="row">
              <span class={`status-dot status-${j().error ? "tight" : j().done ? "ok" : "watch"}`} aria-hidden="true" />
              <span class="row-main">
                <span>{j().error ? `Setting up ${j().host} stopped` : j().done ? `${j().host} is set up${j().move ? " and this server moved there" : ""}` : `Setting up ${j().host}…`}</span>
                <small>{j().done ? `${ago(Date.parse(j().updated) / 1000)}` : (steps(j().move, j().ssh, j()).find(([s]) => s === j().step)?.[1] ?? "Reading its host key")}</small>
              </span>
              <span class="row-end">
                <button class="btn btn-secondary btn-sm" onClick={() => setOpen(true)}>{running() ? "Follow" : "Details"}</button>
              </span>
            </li>
          )}
        </Show>
      </ul>
      <SetupSheet open={open()} job={job() ?? null} onClose={() => setOpen(false)} onStarted={refetch} />
    </div>
  );
}

function SetupSheet(props: { open: boolean; job: Job | null; onClose: () => void; onStarted: () => void }) {
  // a finished setup shows until you start another
  const [fresh, setFresh] = createSignal(false);
  const showJob = () => !!props.job && !(fresh() && props.job.done);
  return (
    <Sheet open={props.open} title={showJob() ? `Setting up ${props.job!.host}` : "Set up a new server"} onClose={() => { setFresh(false); props.onClose(); }} wide>
      <Show when={showJob()} fallback={<SetupForm onStarted={() => { setFresh(false); props.onStarted(); }} />}>
        <Progress job={props.job!} again={() => setFresh(true)} />
      </Show>
    </Sheet>
  );
}

function SetupForm(props: { onStarted: () => void }) {
  const [host, setHost] = createSignal("");
  const [port, setPort] = createSignal("22");
  const [user, setUser] = createSignal("root");
  const [by, setBy] = createSignal<"password" | "key">("password");
  const [secret, setSecret] = createSignal("");
  const [move, setMove] = createSignal(false);
  const [pub, setPub] = createSignal("");
  const [noPw, setNoPw] = createSignal(false);
  const [keep, setKeep] = createSignal(true);
  const [address, setAddress] = createSignal("");
  const [link, setLink] = createSignal(true);
  // with a Cloudflare token for this dashboard's domain, the new server gets a name under it, and its record
  const [info] = createResource(() => api<{ dashboard: string; cloudflare: boolean }>("/api/servers/setup/info", undefined, "").catch(() => undefined));
  const [dns, setDNS] = createSignal(true);
  const [own, setOwn] = createSignal(true);
  const canOwn = () => !move() && underDash() && dns() && link();
  const underDash = () => !!info()?.cloudflare && address().trim().endsWith("." + info()!.dashboard);
  createEffect(() => ({ i: info(), linked: links()?.links.length ?? 0 }), ({ i, linked }) => {
    if (i?.cloudflare && !address()) setAddress(`server-${linked + 2}.${i.dashboard}`);
  });
  // turning passwords off needs a key left to log in with: yours, or the private key you're logging in with
  const canNoPw = () => !!pub().trim() || by() === "key";
  const [check, setCheck] = createSignal(newHostCheck);
  const moveCheck = (event: HostCheckEvent) => setCheck((state) => nextHostCheck(state, event));
  const keys = () => { const now = check(); return "keys" in now ? now.keys : undefined; };
  const problem = () => { const now = check(); return "problem" in now ? now.problem : ""; };
  const busy = () => check().name === "scanning" || check().name === "starting";
  const target = () => ({ host: host().trim(), port: port().trim() || "22", user: user().trim() || "root" });
  // the key to check: ED25519 when there is one, as providers show that first
  const key = () => keys()?.find((k) => k.type === "ED25519") ?? keys()?.[0];

  const scan = async (e: Event) => {
    e.preventDefault();
    const asked = target();
    const address = `${asked.host} ${asked.port}`;
    moveCheck({ name: "scan asked", address });
    try { moveCheck({ name: "keys arrived", address, keys: (await api<{ keys: HostKey[] }>("/api/servers/scan", asked)).keys }); }
    catch (err) { moveCheck({ name: "scan failed", address, problem: (err as Error).message }); }
  };
  const start = async () => {
    moveCheck({ name: "start asked" });
    try {
      await api("/api/servers/setup", { ...target(), fingerprint: key()!.fingerprint, move: move(), publicKey: pub().trim(), noPassword: noPw() && canNoPw(), keepKey: keep(), address: move() ? "" : address().trim(), dns: !move() && underDash() && dns(), link: !move() && link(), own: canOwn() && own(), set: { [by()]: secret() } });
      setSecret("");
      moveCheck({ name: "started" });
      props.onStarted();
    } catch (err) { moveCheck({ name: "start failed", problem: (err as Error).message }); }
  };

  return (
    <form class="stack" onSubmit={scan}>
      <Field label="Address" hint="Its IP, or a hostname pointing at it">
        <input class="input mono" required placeholder="203.0.113.7" autocomplete="off" spellcheck={false} readonly={check().name === "starting"} value={host()} onInput={(e) => { setHost(e.currentTarget.value); moveCheck({ name: "address edited" }); }} />
      </Field>
      <div class="field-row">
        <Field label="SSH port"><input class="input mono" inputmode="numeric" readonly={check().name === "starting"} value={port()} onInput={(e) => { setPort(e.currentTarget.value); moveCheck({ name: "address edited" }); }} /></Field>
        <Field label="User"><input class="input mono" autocomplete="off" spellcheck={false} value={user()} onInput={(e) => setUser(e.currentTarget.value)} /></Field>
      </div>
      <div class="seg" role="group" aria-label="Log in with">
        <button type="button" aria-pressed={by() === "password" ? "true" : "false"} class={{ on: by() === "password" }} onClick={() => { setBy("password"); setSecret(""); }}>Password</button>
        <button type="button" aria-pressed={by() === "key" ? "true" : "false"} class={{ on: by() === "key" }} onClick={() => { setBy("key"); setSecret(""); }}>Private key</button>
      </div>
      <Show when={by() === "password"} fallback={
        <Field label="Private key" hint="The whole file, without a passphrase. Used once to add this server's own key, then forgotten.">
          <textarea class="textarea mono" rows={5} required autocomplete="off" spellcheck={false} placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" value={secret()} onInput={(e) => setSecret(e.currentTarget.value)} />
        </Field>
      }>
        <Field label="Password" hint="Used once to add this server's own key, then forgotten.">
          <input class="input" type="password" required autocomplete="off" value={secret()} onInput={(e) => setSecret(e.currentTarget.value)} />
        </Field>
      </Show>
      <Field label="Your SSH key" hint="Optional: the public key (.pub) from your computer, so you can log in yourself.">
        <textarea class="textarea mono" rows={2} autocomplete="off" spellcheck={false} placeholder="ssh-ed25519 AAAA… you@laptop" value={pub()} onInput={(e) => setPub(e.currentTarget.value)} />
      </Field>
      <div class="actions-row">
        <label class="btn btn-secondary btn-sm file-btn">
          Load a .pub file
          <input type="file" accept=".pub,text/plain" hidden onChange={async (e) => {
            const f = e.currentTarget.files?.[0];
            if (f) setPub((await f.text()).trim());
            e.currentTarget.value = "";
          }} />
        </label>
      </div>
      <Show when={/PRIVATE KEY/.test(pub())}>
        <div class="note note-bad" role="alert"><span>That's your private key: never paste it anywhere. Clear it and use the file ending in .pub instead.</span></div>
      </Show>
      <KeyHelp />
      <label class="switch-row">
        <input type="checkbox" role="switch" checked={noPw() && canNoPw()} disabled={!canNoPw()} onChange={(e) => setNoPw(e.currentTarget.checked)} />
        <span><span>Turn password logins off</span><small>{canNoPw() ? "SSH then takes keys only. Checked with sshd -t before ssh reloads." : "Add your key first (or log in with your private key), so there's still a way in."}</small></span>
      </label>
      <label class="switch-row">
        <input type="checkbox" role="switch" checked={keep()} onChange={(e) => setKeep(e.currentTarget.checked)} />
        <span><span>Keep this server's key there</span><small>A way in for fixing nook there when it's down. Turn it off for a client's server you'll manage: they decide what you can do.</small></span>
      </label>
      <label class="switch-row">
        <input type="checkbox" role="switch" checked={move()} onChange={(e) => setMove(e.currentTarget.checked)} />
        <span><span>Move this server there</span><small>Every app, its data, users and settings, through a last backup. Off: only install nook there.</small></span>
      </label>
      <Show when={!move()}>
        <Field label="Its dashboard address" hint={underDash() && dns()
          ? `A name under this dashboard's. nook adds its record in Cloudflare (DNS only), pointing at ${host().trim() || "the server"}.`
          : `Optional: a name whose DNS (an A record) already points at ${host().trim() || "it"}, like admin2.example.com. It gets a real certificate there.`}>
          <input class="input mono" autocomplete="off" spellcheck={false} placeholder="admin2.example.com" value={address()} onInput={(e) => setAddress(e.currentTarget.value)} />
        </Field>
        <Show when={underDash()}>
          <label class="switch-row">
            <input type="checkbox" role="switch" checked={dns()} onChange={(e) => setDNS(e.currentTarget.checked)} />
            <span><span>Add its DNS record</span><small>Through Cloudflare, with the token this server already has. Off: you add it yourself first.</small></span>
          </label>
        </Show>
        <label class="switch-row">
          <input type="checkbox" role="switch" checked={link()} onChange={(e) => setLink(e.currentTarget.checked)} />
          <span><span>Link it with this server</span><small>{address().trim() ? "Run both from either dashboard, with your logins working on both." : "Run both from either dashboard, with your logins working on both. Without an address they link at its IP, trusting the certificate it shows over SSH; give it one any time and the link follows."}</small></span>
        </label>
        <Show when={underDash() && dns()}>
          <label class="switch-row">
            <input type="checkbox" role="switch" checked={canOwn() && own()} disabled={!link()} onChange={(e) => setOwn(e.currentTarget.checked)} />
            <span><span>Give it its own domain</span><small>{link()
              ? `*.${address().trim()} points at it too, and its apps get names there with a wildcard certificate. It adds records itself for any other names it serves, never replacing one. It gets this server's Cloudflare token over the link.`
              : "Needs the link: the new server gets this server's Cloudflare token over it."}</small></span>
          </label>
        </Show>
      </Show>

      <Show when={key()} fallback={
        <div class="actions-row"><button class="btn" disabled={busy()}>{busy() ? "Reaching it…" : "Check the server"}</button></div>
      }>
        {(k) => (
          <div class="stack">
            <div class="note">
              <span>Its {k().type} host key is <code class="mono fingerprint">{k().fingerprint}</code>. Check it matches the fingerprint your VPS provider shows (its console, or the welcome email). If it doesn't, stop: something else is answering at that address.</span>
            </div>
            <div class="actions-row">
              <Show when={check().name === "confirming move"} fallback={
                <button type="button" class="btn" disabled={busy() || !secret()} onClick={() => move() ? moveCheck({ name: "move asked" }) : start()}>{busy() ? "Starting…" : move() ? "It matches: set it up and move" : "It matches: set it up"}</button>
              }>
                <ConfirmStrip ask="Move every app there? This server's sites go down from its last backup until DNS points at the new one." yes="Move"
                  onNo={() => moveCheck({ name: "move put off" })} onYes={start} />
              </Show>
            </div>
          </div>
        )}
      </Show>
      <Show when={problem()}><div class="note note-bad" role="alert"><span>{problem()}</span></div></Show>
    </form>
  );
}

type OS = "mac" | "linux" | "windows";
const guessOS = (): OS => (/Win/i.test(navigator.userAgent) ? "windows" : /Mac|iPhone|iPad/i.test(navigator.userAgent) ? "mac" : "linux");
const keyHelp: Record<OS, { label: string; copy: string; copyNote: string; make: string; file: string; hidden: string }> = {
  mac: {
    label: "Mac", copy: "pbcopy < ~/.ssh/id_ed25519.pub", copyNote: "Copies it; paste it above.",
    make: 'ssh-keygen -t ed25519 -C "you@example.com"', file: "~/.ssh/id_ed25519.pub", hidden: "In the file picker, Cmd+Shift+Period shows the hidden .ssh folder.",
  },
  linux: {
    label: "Linux", copy: "cat ~/.ssh/id_ed25519.pub", copyNote: "Prints it: copy the one line, and paste it above.",
    make: 'ssh-keygen -t ed25519 -C "you@example.com"', file: "~/.ssh/id_ed25519.pub", hidden: "In the file picker, Ctrl+H shows the hidden .ssh folder.",
  },
  windows: {
    label: "Windows", copy: "Get-Content $env:USERPROFILE\\.ssh\\id_ed25519.pub | Set-Clipboard", copyNote: "Copies it; paste it above.",
    make: 'ssh-keygen -t ed25519 -C "you@example.com"', file: "C:\\Users\\you\\.ssh\\id_ed25519.pub", hidden: "It's in your user folder, under .ssh.",
  },
};

function Cmd(props: { text: string }) {
  return (
    <div class="field-row cmd-row">
      <code class="mono cmd">{props.text}</code>
      <button type="button" class="btn btn-secondary btn-sm" onClick={() => navigator.clipboard?.writeText(props.text)}>Copy</button>
    </div>
  );
}

// How to find your public key, or make one: for your own computer first, with the others a tap away.
function KeyHelp() {
  const [os, setOS] = createSignal<OS>(guessOS());
  const h = () => keyHelp[os()];
  return (
    <details class="key-help">
      <summary>Where's my SSH key?</summary>
      <div class="stack">
        <div class="seg" role="group" aria-label="Your computer">
          {(Object.keys(keyHelp) as OS[]).map((o) => (
            <button type="button" aria-pressed={os() === o ? "true" : "false"} class={{ on: os() === o }} onClick={() => setOS(o)}>{keyHelp[o].label}</button>
          ))}
        </div>
        <p class="hint">Your public key is the file ending in <span class="mono">.pub</span> ({h().file}). It's safe to give out; the file without <span class="mono">.pub</span> is the private half, which never leaves your computer. {os() === "windows" ? "In PowerShell:" : "In a terminal:"}</p>
        <Cmd text={h().copy} />
        <p class="hint">{h().copyNote} An older key may be <span class="mono">id_rsa.pub</span> instead: that works too. Or pick the file with Load a .pub file. {h().hidden}</p>
        <p class="hint">No such file? Make a key, pressing Enter for each question (a passphrase is up to you), then copy it as above:</p>
        <Cmd text={h().make} />
        <p class="hint">On a phone, an SSH app (Termius, Blink) can make a key and show its public half.</p>
      </div>
    </details>
  );
}

function Progress(props: { job: Job; again: () => void }) {
  const at = () => order.indexOf(props.job.step);
  let pre!: HTMLPreElement;
  const stick = () => queueMicrotask(() => { if (pre) pre.scrollTop = pre.scrollHeight; });
  return (
    <div class="stack">
      <ul class="list">
        <For each={steps(props.job.move, props.job.ssh, props.job)}>
          {([s, label]) => {
            const i = order.indexOf(s);
            const state = () => (i < at() || (props.job.done && !props.job.error) ? "ok" : i === at() ? (props.job.error ? "tight" : "watch") : "learning");
            return (
              <li class="row">
                <span class={`status-dot status-${state()}`} aria-hidden="true" />
                <span class="row-main"><span>{label}</span></span>
                <Show when={i === at() && !props.job.done}><span class="row-end"><StatusBadge warn>now</StatusBadge></span></Show>
              </li>
            );
          }}
        </For>
      </ul>
      <Show when={props.job.error}><div class="note note-bad" role="alert"><span>{props.job.error}</span></div></Show>
      <Show when={props.job.done && props.job.move && !props.job.error}>
        <div class="note note-warn">
          <span>Moved. Point DNS for every domain this server served (the Domains page lists them) at {props.job.host}. This server keeps its apps stopped until you retire it.</span>
        </div>
      </Show>
      <Show when={props.job.invite}>
        <Show when={props.job.linked} fallback={
          <div class="note note-warn">
            <span>nook is installed on {props.job.address || props.job.host}. Open its dashboard to make its admin login (one use, 24 hours).{props.job.address ? "" : " Its certificate is self-signed until you set its address, so accept the warning."}</span>
          </div>
        }>
          <div class="note note-warn">
            <span>nook is installed on {props.job.address || props.job.host} and linked: pick it in the server picker at the top, or log in there with your login from here (it gets there within a minute). The link below makes a separate login, if you want one.</span>
          </div>
        </Show>
        <div class="actions-row">
          <Show when={props.job.linked}><button class="btn" onClick={() => { refetchLinks(); location.reload(); }}>Show it in the picker</button></Show>
          <a class={props.job.linked ? "btn btn-secondary" : "btn"} href={props.job.invite} target="_blank" rel="noopener">{props.job.linked ? "Make a login there" : `Open ${props.job.address || props.job.host}'s dashboard`}</a>
        </div>
      </Show>
      <details open={!props.job.done || !!props.job.error}>
        <summary>What it printed</summary>
        <pre class="output log" ref={pre}>{(stick(), props.job.log.join("\n") || "(nothing yet)")}</pre>
      </details>
      <Show when={props.job.done}>
        <div class="actions-row"><button class="btn btn-secondary" onClick={props.again}>Set up another</button></div>
      </Show>
    </div>
  );
}

import { Show, createSignal } from "solid-js";
import { runCmd } from "./api";
import { Confirm, ConfirmStrip, Field, Sheet, StatusBadge } from "./components";
import type { Domains } from "./domaingrants";

type SheetProps = { domains: Domains; open: boolean; onClose: () => void; after: (done?: Promise<unknown>) => void };

export function DefaultDomainSheet(props: SheetProps) {
  const [moving, setMoving] = createSignal(""); // the domain waiting on "Change?"
  const close = () => { setMoving(""); props.onClose(); };
  const change = (to: string) => { close(); props.after(runCmd(`Default domain is now ${to}`, "/api/default-domain", { domain: to })); };
  return (
    <Sheet open={props.open} title="Default domain" onClose={close}>
      <form class="stack" onSubmit={(event) => {
        event.preventDefault();
        const domain = String(new FormData(event.currentTarget).get("domain") || "").trim();
        if (domain !== props.domains.baseDomain) setMoving(domain);
        else if (props.domains.baseDomainUnfinished) change(domain);
      }}>
        <Show when={props.domains.baseDomainUnfinished}>
          <div class="note note-warn"><span>The last change didn't finish, so some apps can still be at their old addresses. Press Change to try again.</span></div>
        </Show>
        <Field label="Domain" hint="New apps get an address under it: an app's blog folder is at blog.example.com.">
          <input class="input" name="domain" value={props.domains.baseDomain} required />
        </Field>
        <Show when={moving()} fallback={<div class="actions-row"><button class="btn">Change</button></div>}>
          {(domain) => (
            <ConfirmStrip ask={`Change it to ${domain()}? Every app at an address under ${props.domains.baseDomain} moves to ${domain()}.`} yes="Change" onNo={() => setMoving("")}
              onYes={() => change(domain())} />
          )}
        </Show>
      </form>
    </Sheet>
  );
}

export function DashboardAddressSheet(props: SheetProps) {
  return (
    <Sheet open={props.open} title="Dashboard address" onClose={props.onClose}>
      <div class="stack">
        <form class="stack" onSubmit={(event) => {
          event.preventDefault();
          const host = String(new FormData(event.currentTarget).get("host") || "");
          props.after(runCmd(host ? `Dashboard address is now ${host}` : "Dashboard address removed", "/api/dashboard-host", { host }));
        }}>
          <Field label="Address" hint={`Add a DNS record that points it to ${props.domains.ip} first. Leave it empty to use only the IP address.`}>
            <input class="input" name="host" value={props.domains.dashboardHost} placeholder={`admin.${props.domains.baseDomain}`} />
          </Field>
          <div class="actions-row"><button class="btn">Save</button></div>
        </form>
        <ul class="list">
          <li class="row">
            <span class="row-main">
              <span>IP address <StatusBadge ok={props.domains.ipAccess}>{props.domains.ipAccess ? "on" : "off"}</StatusBadge></span>
              <small><span class="mono">https://{props.domains.ip}:{props.domains.ipPort}</span></small>
              <small>Keep this on so you can still get in if DNS breaks. Your browser warns about its certificate.</small>
            </span>
            <span class="row-end">
              <Show when={props.domains.ipAccess} fallback={<button class="btn btn-secondary btn-sm" onClick={() => props.after(runCmd("The IP address works again", "/api/ip-access", { on: true }))}>Turn on</button>}>
                <Confirm label="Turn off" yes="Turn off" disabled={!props.domains.dashboardHost} title={props.domains.dashboardHost ? "" : "Set a dashboard address first"}
                  ask="Turn it off? If DNS for the dashboard's address breaks, you'll need SSH to get back in." onYes={() => props.after(runCmd("The IP address is off", "/api/ip-access", { on: false }))} />
              </Show>
            </span>
          </li>
        </ul>
      </div>
    </Sheet>
  );
}

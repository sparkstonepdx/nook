import { For, Show, createMemo, createSignal } from "solid-js";
import { api, attempt, runCmd, switchServer } from "./api";
import { canCallOff, jobWords, moveEnded, sideWords, type AppMoveJob, type AppMoving, type MoveByHand } from "./appmove-words";
import { Confirm, ConfirmStrip, ErrorAlert, Field, Sheet, TokenBox } from "./components";
import { YOURS, current, links, sameEntity } from "./links";
import { live } from "./live";

// Moving an app to another of your servers. This server's helper runs the move, whichever server the app is on, so its
// jobs are always read from this one.

export function createAppMoves() {
  const moves = live<{ jobs: AppMoveJob[] }>("appMoves", undefined, { server: "" });
  const jobs = () => moves.data()?.jobs ?? [];
  const isHere = (id: string) => id === current()?.id;
  return {
    jobs,
    poke: moves.poke,
    /** The app's move away from the server being acted on. */
    leaving: (app: string) => jobs().find((job) => job.app === app && isHere(job.from) && !moveEnded(job)),
    /** Where an app went that isn't on the server being acted on any more. */
    moved: (app: string) => jobs().find((job) => job.app === app && isHere(job.from) && job.state === "moved"),
    covers: (app: string) => jobs().some((job) => job.app === app && (isHere(job.from) || isHere(job.to)) && !moveEnded(job)),
  };
}
export type AppMoves = ReturnType<typeof createAppMoves>;

// On an app's page: moving it to another linked server, or how far that is.
export function MoveRow(props: { app: string; moves: AppMoves }) {
  const [open, setOpen] = createSignal(false);
  const job = () => props.moves.leaving(props.app);
  return (
    <Show when={job() || (current()?.entity === YOURS && sameEntity().length > 1)}>
      <ul class="list">
        <li><button class="row" onClick={() => setOpen(true)}><span class="row-main"><span>{job() ? jobWords(job()!).title : "Move to another server"}</span><small>{job() ? jobWords(job()!).detail : "Its folder, data and settings, through a backup both servers use"}</small></span><span class="row-end"><span class="chev">›</span></span></button></li>
      </ul>
      <Show when={open()}><MoveSheet app={props.app} moves={props.moves} onClose={() => setOpen(false)} /></Show>
    </Show>
  );
}

// The move to begin, and then the one that began, to its end.
function MoveSheet(props: { app: string; moves: AppMoves; onClose: () => void }) {
  const [begun, setBegun] = createSignal<AppMoveJob>();
  const id = begun()?.id ?? props.moves.leaving(props.app)?.id;
  const job = () => { const known = begun()?.id ?? id; return known ? props.moves.jobs().find((candidate) => candidate.id === known) ?? begun() : undefined; };
  return (
    <Show when={job()} fallback={<BeginSheet app={props.app} onClose={props.onClose} onBegun={(move) => { setBegun(move); props.moves.poke(); }} />}>
      {(move) => <JobSheet job={move()} moves={props.moves} onClose={props.onClose} />}
    </Show>
  );
}

function BeginSheet(props: { app: string; onClose: () => void; onBegun: (job: AppMoveJob) => void }) {
  const targets = () => sameEntity().filter((server) => server.id !== current()?.id);
  const [to, setTo] = createSignal("");
  const [asking, setAsking] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");
  const target = () => targets().find((server) => server.id === (to() || targets()[0]?.id));
  const begin = async () => {
    setAsking(false); setBusy(true); setError("");
    try { props.onBegun(await api<AppMoveJob>(`/api/apps/${props.app}/move`, { to: target()!.id })); }
    catch (failed) { setError((failed as Error).message); }
    setBusy(false);
  };
  return (
    <Sheet open title={`Move ${props.app}`} onClose={props.onClose} wide>
      <div class="stack">
        <p class="hint">{props.app} stops on {current()?.name}, is backed up, and starts on the other server from that backup, with its settings. Both servers need to back up to the same repository. An app using or providing a service (a database) can't move this way yet.</p>
        <Field label="To">
          <select class="select" value={target()?.id} onChange={(event) => setTo(event.currentTarget.value)}>
            <For each={targets()}>{(server) => <option value={server.id}>{server.name}{server.here ? " (this dashboard)" : ""}</option>}</For>
          </select>
        </Field>
        <ErrorAlert error={error()} />
        <div class="actions-row">
          <Show when={asking()} fallback={<button class="btn" disabled={busy() || !target()} onClick={() => setAsking(true)}>{busy() ? "Checking both servers…" : `Move to ${target()?.name ?? ""}`}</button>}>
            <ConfirmStrip ask={`Move ${props.app}? Its sites are down until it's started there and DNS points at ${target()?.name}. The copy on ${current()?.name} is deleted once it's running there.`} yes="Move"
              onNo={() => setAsking(false)} onYes={begin} />
          </Show>
        </div>
      </div>
    </Sheet>
  );
}

function JobSheet(props: { job: AppMoveJob; moves: AppMoves; onClose: () => void }) {
  const words = () => jobWords(props.job);
  const act = async (failed: string, path: string) => {
    const done = await attempt(failed, () => api(`/api/moves/${props.job.id}/${path}`, {}, ""));
    props.moves.poke();
    return done;
  };
  const putAway = async () => { if (await act(`Couldn't put ${props.job.app}'s move away`, "put-away")) props.onClose(); };
  return (
    <Sheet open title={words().title} onClose={props.onClose} wide>
      <div class="stack">
        <div class="note" classList={{ "note-bad": words().tight, "note-warn": !words().tight }} role="status"><span>{words().detail}</span></div>
        <Show when={!moveEnded(props.job)}><p class="hint">You can close this page: the move goes on. The home page shows how far it is.</p></Show>
        <Show when={props.job.state === "moved" && props.job.token}><TokenBox token={props.job.token!} note="It's kept here until you press Done. Store it as the repo's NOOK_TOKEN secret first." /></Show>
        <div class="actions-row">
          <Show when={canCallOff(props.job)}>
            <Confirm label="Call it off" class="btn btn-secondary" yes="Call it off" ask={`Call off the move, and start ${props.job.app} on ${props.job.fromName} again?`} onYes={() => act("Couldn't call it off", "call-off")} />
          </Show>
          <Show when={!moveEnded(props.job) && props.job.problem}>
            <Confirm label="Stop trying" yes="Stop trying" onYes={putAway}
              ask={`nook stops this move where it is, and ${props.job.app} may be stopped on both servers. Each server's home page then lets you start it or delete its copy.`} />
          </Show>
          <Show when={props.job.state === "moved"}><button class="btn btn-secondary" onClick={() => switchServer(props.job.to === links()?.self?.id ? "" : props.job.to, `/apps/${props.job.app}`)}>Open it there</button></Show>
          <Show when={moveEnded(props.job)} fallback={<button class="btn" onClick={props.onClose}>Close</button>}><button class="btn" onClick={putAway}>Done</button></Show>
        </div>
      </div>
    </Sheet>
  );
}

// On the home page: a move that this server runs, or ran.
export function JobButton(props: { job: AppMoveJob; moves: AppMoves }) {
  const [open, setOpen] = createSignal(false);
  return (
    <>
      <button class="btn btn-secondary btn-sm" onClick={() => setOpen(true)}>See the move</button>
      <Show when={open()}><JobSheet job={props.job} moves={props.moves} onClose={() => setOpen(false)} /></Show>
    </>
  );
}

const outcome = (app: string, offer: MoveByHand) => (offer.do === "remove" ? `Deleted this copy of ${app}` : `${app} is starting here`);
const sameOffers = (before: MoveByHand[], after: MoveByHand[]) => JSON.stringify(before) === JSON.stringify(after);

// For when the server that runs the move can't finish it.
export function MoveByHandButtons(props: { app: string; moving: AppMoving; after: (done: Promise<unknown>) => void }) {
  const offers = createMemo(() => sideWords(props.app, props.moving).byHand, [], { equals: sameOffers });
  return (
    <For each={offers()}>
      {(offer) => <Confirm label={offer.label} class="btn btn-secondary btn-sm" ask={offer.ask} yes={offer.label}
        onYes={() => props.after(runCmd(outcome(props.app, offer), `/api/apps/${props.app}/move/by-hand`, { do: offer.do, sure: offer.sure }))} />}
    </For>
  );
}

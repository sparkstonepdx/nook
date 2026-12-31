// Where a Store sheet is. The request that starts an install or update answers once nook has it in hand; how it ends
// is in the job, which can take as long as nook's earlier changes do.
export type Phase = "form" | "running" | "following" | "done" | "failed";

type Job = { started: string; done?: boolean; error?: string };

/** What to show: a followed job's own outcome. `before` is when the job that was there beforehand started. */
export function shownPhase(phase: Phase, job: Job | undefined, before?: string): Phase {
  if (phase !== "following") return phase;
  if (!job?.done || job.started === before) return "running";
  return job.error ? "failed" : "done";
}

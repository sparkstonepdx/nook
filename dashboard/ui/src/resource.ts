import { createEffect, createMemo, createSignal } from "solid-js";

/**
 * Something read from the server, for a section that shows it with its own loading and error text. The last value
 * stays on screen while it's read again, and an error keeps it too. (Solid's async memos hold the whole update until
 * the answer is in, which isn't what these pages want.)
 */
export type Resource<T> = {
  (): T | undefined;
  readonly loading: boolean;
  readonly error: Error | undefined;
  readonly latest: T | undefined;
};
export type ResourceActions<T> = { refetch: () => Promise<void>; mutate: (value: T) => void };

type Nothing = undefined | null | false;

export function createResource<T>(fetcher: () => Promise<T>): [Resource<T>, ResourceActions<T>];
/** source is tracked: a change reads again, and undefined, null or false means there's nothing to read for now. */
export function createResource<T, S>(source: () => S | Nothing, fetcher: (source: S) => Promise<T>): [Resource<T>, ResourceActions<T>];
export function createResource<T, S>(first: (() => S | Nothing) | (() => Promise<T>), second?: (source: S) => Promise<T>): [Resource<T>, ResourceActions<T>] {
  const source = (second ? first : () => true) as () => S | Nothing;
  const fetcher = (second ?? first) as (source: S) => Promise<T>;
  const [held, hold] = createSignal<{ value?: T }>({});
  const [error, setError] = createSignal<Error>();
  const [loading, setLoading] = createSignal(true);
  let asked: S | Nothing;
  let latestRead = 0; // an answer that arrives after a newer question is dropped

  const read = async () => {
    const thisRead = ++latestRead;
    if (asked === undefined || asked === null || asked === false) { setLoading(false); return; }
    setLoading(true);
    try {
      const value = await fetcher(asked);
      if (thisRead !== latestRead) return;
      hold({ value });
      setError(undefined);
    } catch (problem) {
      if (thisRead !== latestRead) return;
      setError(problem instanceof Error ? problem : new Error(String(problem)));
    }
    setLoading(false);
  };
  const question = createMemo(source);
  createEffect(question, (value) => { asked = value; void read(); });

  const value = () => held().value;
  const resource = Object.defineProperties(value, {
    loading: { get: loading },
    error: { get: error },
    latest: { get: value },
  }) as Resource<T>;
  return [resource, { refetch: read, mutate: (next) => { latestRead++; hold({ value: next }); setError(undefined); setLoading(false); } }];
}

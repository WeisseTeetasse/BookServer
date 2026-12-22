// The app's QueryClient. Its MutationCache is the one place where a failed
// change is noticed: whatever the component that started it does (or whether
// it is still there), the failure is shown, unless the mutation says that it
// shows it itself (`meta.inline`).
import { MutationCache, QueryClient, type DefaultOptions, type Mutation, type MutationOptions } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { ApiError } from "./client";
import { useFailures } from "../state/failures";

/** Whether this error is shown where the change was made, so the app-wide message is left out. */
export type Inline = boolean | ((error: Error) => boolean);

declare module "@tanstack/react-query" {
  interface Register {
    mutationMeta: {
      /** What to say when it fails, e.g. "The shelf was not deleted". Built from the variables where that helps. */
      failed: string | ((variables: never) => string);
      inline?: Inline;
    };
  }
}

/** What went wrong, in words for the person, without a full stop. */
export function reason(e: unknown): string {
  // fetch() rejects with a TypeError when there is no answer; its text is the browser's ("Load failed" in Safari).
  if (e instanceof TypeError) return "the server did not answer";
  return ((e as Error | undefined)?.message || "unknown error").replace(/\.$/, "");
}

/** Words for the person as a sentence. */
export const sentence = (s: string) => `${s[0].toUpperCase()}${s.slice(1)}.`;

/** A query that failed with nothing cached to show (cached data stays on screen through a failed refetch). */
export const failed = (q: { isError: boolean; data?: unknown }) => q.isError && q.data === undefined;

/** The server itself says that there is no such thing (400: the id in the address is not one). Not when it did not answer. */
export const gone = (e: unknown) => e instanceof ApiError && (e.status === 404 || e.status === 400);

/** A page about one thing has nothing to show: it could not be loaded, or it is no longer there. */
export const missing = (q: { isError: boolean; error: unknown; data?: unknown }) => failed(q) || (q.isError && gone(q.error));

/** A change this UI did not even send, for a reason that trying the same again cannot change. */
export class NotSentError extends Error {}

/** Trying the same again can help: no answer, or the server had a problem. Not when it was refused. */
export const worthRetry = (e: unknown) =>
  !(e instanceof NotSentError) && (!(e instanceof ApiError) || e.status >= 500 || e.status === 429);

const titleOf = (m: Mutation<unknown, unknown, unknown>, variables: unknown) => {
  const t = m.meta?.failed;
  return typeof t === "function" ? t(variables as never) : (t ?? "That did not work");
};

export function createQueryClient(defaultOptions?: DefaultOptions) {
  const cache: MutationCache = new MutationCache({
    onError: (error, variables, _result, mutation, { client }) => {
      const inline = mutation.meta?.inline;
      if (typeof inline === "function" ? inline(error) : inline) return;
      const title = titleOf(mutation, variables);
      useFailures.getState().report({
        title,
        text: sentence(reason(error)),
        retry: worthRetry(error)
          ? () => {
              // No component waits for this run, so its failure is always shown here.
              const options = { ...mutation.options, meta: { ...mutation.meta, failed: title, inline: false } };
              cache.build(client, options as MutationOptions<unknown, Error, unknown>).execute(variables).catch(() => {});
            }
          : undefined,
      });
    },
    onSuccess: (_data, variables, _result, mutation) => useFailures.getState().dismiss(titleOf(mutation, variables)),
  });
  return new QueryClient({ mutationCache: cache, defaultOptions });
}

/**
 * For a component that shows a mutation's error itself: pass the result as
 * `meta.inline`. Once the component is gone (or `when` is false) nobody would
 * see it there, so the app-wide message takes over.
 */
export function useShownHere(when = true): () => boolean {
  const here = useRef(false);
  useEffect(() => {
    here.current = when;
    return () => {
      here.current = false;
    };
  }, [when]);
  return useRef(() => here.current).current;
}

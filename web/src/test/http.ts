// The network boundary for tests: one fake `fetch` that every request of the
// app goes through. The typed client (openapi-fetch) keeps the fetch it saw
// when it was created, so this module replaces globalThis.fetch once, before
// any app module loads (it is imported by setup.ts), and tests only change
// what the fake answers.
import { vi } from "vitest";

export interface Req {
  method: string;
  url: URL;
  /** Path without the query, e.g. /api/books/7 */
  path: string;
  query: URLSearchParams;
  /** Parsed JSON body, or the raw text, or undefined */
  body: unknown;
}

export type Answer = Response | Promise<Response>;
type Handler = (req: Req) => Answer;
/** A JSON body answered with 200. */
type Json = object | string | number | boolean | null;

export const fetchMock = vi.fn<typeof fetch>();
globalThis.fetch = fetchMock;

// A browser resolves "/api/..." against the page; Node's Request needs an
// absolute URL. Same behaviour as in the browser, for the client's requests.
const NodeRequest = globalThis.Request;
globalThis.Request = class Request extends NodeRequest {
  constructor(input: RequestInfo | URL, init?: RequestInit) {
    super(typeof input === "string" || input instanceof URL ? new URL(String(input), location.href) : input, init);
  }
} as typeof Request;

/** Every request the app made since the test started, oldest first. */
export const requests: Req[] = [];

export function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

/** An API error as the server sends it: `{ "error": "..." }`. */
export function apiError(status: number, error = "server error"): Response {
  return json({ error }, status);
}

/** A promise you resolve from the test, for requests that should stay in flight. */
export function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

/** Records the request at once (so call counts are exact), then reads its body. */
async function toReq(input: RequestInfo | URL, init?: RequestInit): Promise<Req> {
  const r = input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
  const url = new URL(r.url, location.href);
  const req: Req = { method: r.method.toUpperCase(), url, path: url.pathname, query: url.searchParams, body: undefined };
  requests.push(req);
  const text = r.body ? await r.clone().text() : "";
  if (text) {
    try {
      req.body = JSON.parse(text);
    } catch {
      req.body = text;
    }
  }
  return req;
}

/**
 * Answers requests with `handler`. Routes are matched by "METHOD /path"
 * (exact) when `routes` is an object; a value is either a Response factory
 * or a JSON body for 200. Anything not listed fails loudly with 599, so a
 * forgotten request shows up as an error instead of hanging.
 */
export function serve(routes: Record<string, Handler | Json> | Handler) {
  fetchMock.mockImplementation(async (input, init) => {
    const req = await toReq(input as RequestInfo, init);
    if (typeof routes === "function") return routes(req);
    const hit = routes[`${req.method} ${req.path}`];
    if (hit === undefined) return apiError(599, `test: no answer for ${req.method} ${req.path}`);
    return typeof hit === "function" ? (hit as Handler)(req) : json(hit);
  });
}

/** Requests matching method and path (exact path, or a RegExp). */
export function sent(method: string, path: string | RegExp): Req[] {
  return requests.filter((r) => r.method === method && (typeof path === "string" ? r.path === path : path.test(r.path)));
}

export function resetHttp() {
  requests.length = 0;
  fetchMock.mockReset();
  serve({});
}

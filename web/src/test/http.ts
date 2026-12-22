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
  /** Parsed JSON body, the raw text, the fields of an upload form, or undefined */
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

// ---- requests nobody answered ----

/** Requests that had no answer and were not expected to, since the last check. */
const unmatched: string[] = [];
/** Requests a test says it leaves unanswered on purpose. */
const expected: { method: string; path: string | RegExp; used: boolean }[] = [];
/** Errors thrown by a test's own handler; the app sees them as a lost connection. */
const broken: string[] = [];
/** Requests whose body is still being read, so not matched to a route yet. */
const arriving = new Set<Promise<unknown>>();

const matches = (path: string, want: string | RegExp) => (typeof want === "string" ? path === want : want.test(path));

/**
 * The answer for a request the test has no route for: 599, and the test fails
 * when it ends (see checkUnmatched). Handlers written as a function end with
 * `return noAnswer(r)`.
 */
export function noAnswer(req: Req): Response {
  const hit = expected.find((e) => e.method === req.method && matches(req.path, e.path));
  const line = `${req.method} ${req.path}${req.url.search}`;
  if (hit) hit.used = true;
  else unmatched.push(line);
  return apiError(599, `test: no answer for ${line}`);
}

/**
 * Says that this test leaves a request unanswered on purpose (it gets the
 * 599). The request must really come, or the test fails too. To test how the
 * app handles an error, answer with `apiError(500)` instead.
 */
export function expectUnmatched(method: string, path: string | RegExp) {
  expected.push({ method, path, used: false });
}

/** Fails if a request had no answer, or an expected one never came. Run after every test by setup.ts. */
export async function checkUnmatched() {
  while (arriving.size) await Promise.allSettled([...arriving]);
  const missing = unmatched.splice(0);
  const unused = expected.splice(0).filter((e) => !e.used);
  const problems = [
    ...broken.splice(0).map((e) => `the fake server threw: ${e}`),
    ...[...new Set(missing)].map((m) => `no answer for ${m} (add a route to serve())`),
    ...unused.map((e) => `expectUnmatched: ${e.method} ${e.path} was never requested`),
  ];
  if (problems.length) throw new Error(`The requests of this test do not match its fake server:\n  ${problems.join("\n  ")}`);
}

/** Records the request at once (so call counts are exact), then reads its body. */
async function toReq(input: RequestInfo | URL, init?: RequestInit): Promise<Req> {
  // An upload form is kept as its fields: Node cannot read a jsdom File.
  const form = init?.body instanceof FormData ? init.body : undefined;
  const r =
    input instanceof Request ? input : new Request(new URL(String(input), location.href), form ? { ...init, body: undefined } : init);
  const url = new URL(r.url, location.href);
  const req: Req = { method: r.method.toUpperCase(), url, path: url.pathname, query: url.searchParams, body: undefined };
  requests.push(req);
  if (form) req.body = Object.fromEntries(form);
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
 * or a JSON body for 200. Anything not listed is answered with 599 and fails
 * the test when it ends, even if the app copes with the error.
 */
export function serve(routes: Record<string, Handler | Json> | Handler) {
  fetchMock.mockImplementation(async (input, init) => {
    // The answer is wrapped, so a request kept in flight by the test counts as
    // matched as soon as its route is found.
    const routed = toReq(input as RequestInfo, init).then((req) => ({ answer: route(routes, req) }));
    arriving.add(routed);
    const { answer } = await routed.finally(() => arriving.delete(routed));
    return answer;
  });
}

function route(routes: Record<string, Handler | Json> | Handler, req: Req): Answer {
  const hit = typeof routes === "function" ? routes : routes[`${req.method} ${req.path}`];
  if (hit === undefined) return noAnswer(req);
  if (typeof hit !== "function") return json(hit);
  try {
    return (hit as Handler)(req);
  } catch (e) {
    // A failed expect() in a handler, say. For a lost connection, return
    // Promise.reject(new TypeError(...)) instead.
    broken.push(`${req.method} ${req.path}: ${e instanceof Error ? e.message : String(e)}`);
    throw e;
  }
}

/** Requests matching method and path (exact path, or a RegExp). */
export function sent(method: string, path: string | RegExp): Req[] {
  return requests.filter((r) => r.method === method && matches(r.path, path));
}

/**
 * Everything the app asked the server to change, oldest first: each request
 * that is not a GET, with its query and body. Compare the whole list, so an
 * extra or repeated write fails too. A body without a key is not the same as
 * one with the key set to null.
 */
export function writes() {
  return requests
    .filter((r) => r.method !== "GET")
    .map((r) => ({ method: r.method, path: r.path, query: r.url.search, body: r.body }));
}

/** One entry of writes(). */
export const write = (method: string, path: string, body?: unknown, query = "") => ({ method, path, query, body });

export function resetHttp() {
  requests.length = 0;
  unmatched.length = 0;
  expected.length = 0;
  broken.length = 0;
  fetchMock.mockReset();
  serve({});
}

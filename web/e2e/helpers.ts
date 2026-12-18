// Shared helpers for the browser end-to-end tests.
import { expect, type APIRequestContext, type Page } from "@playwright/test";
import path from "node:path";

/** Path of a test EPUB written by server/cmd/mkepub. */
export function epub(name: string): string {
  const dir = process.env.E2E_EPUBS;
  if (!dir) throw new Error("E2E_EPUBS is not set: run the e2e tests with scripts/test.sh e2e");
  return path.join(dir, name);
}

/**
 * Answers that are not errors: an unset preference is 404 by design
 * (GET /api/prefs/{key}), and the UI then uses its default.
 */
const EXPECTED = [/^HTTP 404 GET \/api\/prefs\//];

/**
 * Collects uncaught page errors, console errors and error answers (4xx/5xx)
 * other than the expected ones. WebKit's console line for a failed request
 * ("Failed to load resource") is left to the answer check, which says which.
 */
export function watchErrors(page: Page, allow: RegExp[] = []) {
  const seen: string[] = [];
  const ok = (s: string) => [...EXPECTED, ...allow].some((r) => r.test(s)) || s.startsWith("Failed to load resource");
  page.on("pageerror", (e) => seen.push(`pageerror: ${e.message}`));
  page.on("console", (m) => {
    if (m.type() === "error" && !ok(m.text())) seen.push(`console.error: ${m.text()}`);
  });
  page.on("response", (r) => {
    const line = `HTTP ${r.status()} ${r.request().method()} ${new URL(r.url()).pathname}`;
    if (r.status() >= 400 && !ok(line)) seen.push(line);
  });
  return {
    seen,
    expectNone: () => expect(seen, "errors in the page").toEqual([]),
  };
}

/** A book's id by its exact title, through the API. */
export async function bookId(request: APIRequestContext, title: string): Promise<number> {
  const res = await request.get(`/api/books?q=${encodeURIComponent(title)}&limit=50`);
  expect(res.ok()).toBeTruthy();
  const body = (await res.json()) as { items: { id: number; title: string }[] };
  const hit = body.items.find((b) => b.title === title);
  if (!hit) throw new Error(`no book titled ${title}`);
  return hit.id;
}

/** Waits until every background job has ended. */
export async function jobsIdle(request: APIRequestContext) {
  await expect
    .poll(async () => {
      const r = await request.get("/api/jobs?status=queued,running");
      return ((await r.json()) as { items: unknown[] }).items.length;
    }, { timeout: 30_000 })
    .toBe(0);
}

/**
 * Makes the page behave like the real server on the home network: opened
 * over plain http by host name, so it is not a secure context and APIs such
 * as crypto.randomUUID do not exist. The tests' 127.0.0.1 is a secure
 * context, which once hid that every upload failed on the real server.
 */
export async function asOnHomeNetwork(page: Page) {
  await page.addInitScript(() => {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    delete (Crypto.prototype as any).randomUUID;
    Object.defineProperty(Crypto.prototype, "subtle", { get: () => undefined });
    Object.defineProperty(window, "isSecureContext", { get: () => false });
  });
}

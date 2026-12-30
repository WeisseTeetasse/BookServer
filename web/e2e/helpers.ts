// Shared helpers for the browser end-to-end tests. Specs import `test` from
// here: it gives every test an empty library and checks its jobs afterwards.
import { readFileSync } from "node:fs";
import path from "node:path";
import { expect, test as base, type APIRequestContext, type Page, type Request } from "@playwright/test";
import type { components } from "../src/api/schema";

type Job = components["schemas"]["Job"];
type ImportResult = components["schemas"]["ImportResult"];
type Book = components["schemas"]["Book"];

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
 * Collects uncaught page errors, console errors, error answers (4xx/5xx) and
 * requests that got no answer at all, other than the expected ones. WebKit's
 * console line for a failed request ("Failed to load resource") is left to
 * the request checks, which say which.
 *
 * A request without an answer is fine only if it is a GET the browser
 * cancelled for a known reason: the page it belonged to was left, or it is a
 * search that newer typing replaced.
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
  let visits = 0; // full page loads so far
  const visitOf = new Map<Request, number>();
  const cancelled: { line: string; visit: number }[] = [];
  page.on("request", (r) => {
    if (r.isNavigationRequest() && r.frame() === page.mainFrame()) visits++;
    visitOf.set(r, visits);
  });
  page.on("requestfailed", (r) => {
    const why = r.failure()?.errorText ?? "";
    const where = new URL(r.url()).pathname;
    const line = `no answer (${why}) ${r.method()} ${where}`;
    if (ok(line)) return;
    if (/cancell?ed/i.test(why) && r.method() === "GET") {
      // WebKit reports these before the navigation that caused them, so
      // whether the page was left is only known at the end.
      if (!/^\/api\/search(\/|$)/.test(where)) cancelled.push({ line, visit: visitOf.get(r) ?? visits });
    } else seen.push(line);
  });
  return {
    expectNone: () =>
      expect([...seen, ...cancelled.filter((c) => c.visit === visits).map((c) => c.line)], "errors in the page").toEqual([]),
  };
}

async function getJSON<T>(request: APIRequestContext, url: string): Promise<T> {
  const res = await request.get(url);
  expect(res.ok(), `GET ${url}: ${res.status()}`).toBeTruthy();
  return (await res.json()) as T;
}

export const getBook = (request: APIRequestContext, id: number) => getJSON<Book>(request, `/api/books/${id}`);

/**
 * Waits until no background job is queued or running. Says nothing about how
 * they ended (see jobDone), nor about work not queued yet: the KEPUB and text
 * index jobs of a new book start some seconds after its import.
 */
export async function jobsIdle(request: APIRequestContext) {
  await expect
    .poll(async () => (await getJSON<{ items: Job[] }>(request, "/api/jobs?status=queued,running")).items.length, { timeout: 30_000 })
    .toBe(0);
}

/** Fails unless the job ended well, for every file or book it worked on. */
function expectSucceeded(job: Job) {
  const name = `job ${job.id} (${job.kind})`;
  expect(job.status, `${name}: ${job.error ?? ""}`).toBe("done");
  expect(job.result?.failed ?? [], `${name}: failed files or books`).toEqual([]);
}

/** Waits for one job to end and checks that it succeeded. */
export async function jobDone(request: APIRequestContext, id: number): Promise<Job> {
  let job!: Job;
  await expect
    .poll(async () => {
      job = await getJSON<Job>(request, `/api/jobs/${id}`);
      return ["done", "failed", "canceled"].includes(job.status);
    }, { timeout: 30_000, message: `job ${id} ends` })
    .toBe(true);
  expectSucceeded(job);
  return job;
}

/** Waits for an import job; the new books' ids, in the order of `files`. Every file must have become a new book. */
export async function importedIds(request: APIRequestContext, jobId: number, files: string[]): Promise<number[]> {
  const { imported, duplicates } = (await jobDone(request, jobId)).result as unknown as ImportResult;
  expect(duplicates, "files skipped as already in the library").toEqual([]);
  expect(imported.map((f) => f.file).sort()).toEqual([...files].sort());
  return files.map((name) => imported.find((f) => f.file === name)!.bookId);
}

/** Uploads test EPUBs through the API, as another UI would; returns the new books' ids in the same order. */
export async function addBooks(request: APIRequestContext, ...files: string[]): Promise<number[]> {
  const form = new FormData();
  for (const f of files) form.append("files", new File([readFileSync(epub(f))], f, { type: "application/epub+zip" }));
  const res = await request.post("/api/uploads", { multipart: form });
  expect(res.status()).toBe(202);
  return importedIds(request, ((await res.json()) as Job).id, files);
}

/** Runs something that uploads in the page; returns the id of the import job it started. */
export async function uploadJob(page: Page, act: () => Promise<unknown>): Promise<number> {
  const [res] = await Promise.all([
    page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === "/api/uploads"),
    act(),
  ]);
  expect(res.status()).toBe(202);
  return ((await res.json()) as Job).id;
}

/** Waits until each book has its EPUB and the KEPUB made from it. */
export async function expectKepubs(request: APIRequestContext, ids: number[]) {
  for (const id of ids) {
    await expect
      .poll(async () => ((await getBook(request, id)).files ?? []).filter((f) => f.size > 0).map((f) => f.format).sort(), {
        timeout: 20_000,
        message: `files of book ${id}`,
      })
      .toEqual(["epub", "kepub"]);
  }
}

/** Removes every book, shelf and Kobo, so a test never sees what another one left. */
async function emptyLibrary(request: APIRequestContext) {
  await jobsIdle(request); // no job may still be working on a book removed here
  const { devices } = await getJSON<{ devices: { id: number }[] }>(request, "/api/kobo");
  for (const d of devices) expect((await request.delete(`/api/kobo/devices/${d.id}`)).ok()).toBeTruthy();
  const shelves = await getJSON<{ items: { id: number }[] }>(request, "/api/shelves");
  for (const s of shelves.items) expect((await request.delete(`/api/shelves/${s.id}`)).ok()).toBeTruthy();
  const books = await getJSON<{ items: { id: number }[] }>(request, "/api/books?limit=200");
  if (books.items.length > 0) {
    const res = await request.post("/api/books/delete", { data: { bookIds: books.items.map((b) => b.id) } });
    expect(res.ok()).toBeTruthy();
  }
  expect((await getJSON<{ total: number }>(request, "/api/books")).total).toBe(0);
  expect((await getJSON<{ total: number }>(request, "/api/review")).total).toBe(0); // review items go with their books
}

/**
 * The tests share one server, so each starts by emptying the library and
 * adds the books it needs itself. Afterwards every job the test started,
 * also those it did not wait for, must have succeeded.
 */
export const test = base.extend<{ freshLibrary: void }>({
  freshLibrary: [
    async ({ request }, use) => {
      await emptyLibrary(request);
      // Preferences outlive a test's books: forget which one an earlier test put first on Home.
      expect((await request.put("/api/prefs/web.home.featured", { data: { value: 0 } })).ok()).toBeTruthy();
      const jobs = async () => (await getJSON<{ items: Job[] }>(request, "/api/jobs?limit=500")).items;
      const before = Math.max(0, ...(await jobs()).map((j) => j.id));
      await use();
      // The list that shows them all ended is the one judged: a delayed index
      // job can start between two requests.
      let ended: Job[] = [];
      await expect
        .poll(async () => {
          ended = (await jobs()).filter((j) => j.id > before);
          return ended.filter((j) => j.status === "queued" || j.status === "running").length;
        }, { timeout: 30_000 })
        .toBe(0);
      ended.forEach(expectSucceeded);
    },
    { auto: true },
  ],
});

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

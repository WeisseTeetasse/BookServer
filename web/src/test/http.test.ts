// The fake server's own rules: a request without an answer fails the test,
// unless the test says it expects that. Each case runs the check that
// setup.ts runs after every test, and looks at what it says.
import { describe, expect, it } from "vitest";
import { api } from "../api/client";
import { checkUnmatched, deferred, expectUnmatched, json, noAnswer, requests, serve, write, writes } from "./http";

const status = async (path: string, init?: RequestInit) => (await fetch(path, init)).status;

describe("requests without an answer", () => {
  it("fail the test, also when the app copes with the 599", async () => {
    serve({ "GET /api/books": { items: [] } });
    expect(await status("/api/books")).toBe(200);
    expect(await status("/api/shelves?limit=5")).toBe(599);
    await expect(checkUnmatched()).rejects.toThrow("no answer for GET /api/shelves?limit=5");
    await expect(checkUnmatched()).resolves.toBeUndefined(); // reported once
  });

  it("fail it for the right path with another method", async () => {
    serve({ "GET /api/books/7": {} });
    expect(await status("/api/books/7", { method: "DELETE" })).toBe(599);
    await expect(checkUnmatched()).rejects.toThrow("no answer for DELETE /api/books/7");
  });

  it("fail it from a handler function too", async () => {
    serve((r) => (r.path === "/api/books" ? json([]) : noAnswer(r)));
    await status("/api/jobs");
    await expect(checkUnmatched()).rejects.toThrow("no answer for GET /api/jobs");
  });

  it("fail it even when nobody waited for them", async () => {
    void fetch("/api/books/7/reading", { method: "PATCH", body: JSON.stringify({ status: "read" }) });
    await expect(checkUnmatched()).rejects.toThrow("no answer for PATCH /api/books/7/reading");
  });

  it("are fine when expected", async () => {
    expectUnmatched("GET", /^\/api\/books\/\d+$/);
    expect(await status("/api/books/7")).toBe(599);
    await expect(checkUnmatched()).resolves.toBeUndefined();
  });

  it("must come when expected", async () => {
    expectUnmatched("GET", "/api/books");
    await expect(checkUnmatched()).rejects.toThrow("GET /api/books was never requested");
  });

  it("an answer that stays in flight is an answer", async () => {
    const answer = deferred<Response>();
    serve({ "GET /api/books": () => answer.promise });
    const waiting = status("/api/books");
    await expect(checkUnmatched()).resolves.toBeUndefined();
    answer.resolve(json([]));
    expect(await waiting).toBe(200);
  });

  it("a handler that throws fails the test; a lost connection does not", async () => {
    serve({
      "GET /api/books": () => {
        throw new Error("expected 1 to be 2");
      },
      "GET /api/jobs": () => Promise.reject(new TypeError("Load failed")),
    });
    await expect(status("/api/jobs")).rejects.toThrow("Load failed");
    await expect(checkUnmatched()).resolves.toBeUndefined();
    await expect(status("/api/books")).rejects.toThrow();
    await expect(checkUnmatched()).rejects.toThrow("GET /api/books: expected 1 to be 2");
  });
});

describe("writes()", () => {
  it("lists every change with query and body, in order, and no reads", async () => {
    serve((r) => json(r.body ?? {}));
    await api.GET("/books");
    await api.PUT("/books/{bookId}/review", { params: { path: { bookId: 7 } }, body: { rating: 4, text: "", spoilers: false } });
    await status("/api/books/7?force=true", { method: "DELETE" });
    expect(requests).toHaveLength(3);
    expect(writes()).toEqual([
      write("PUT", "/api/books/7/review", { rating: 4, text: "", spoilers: false }),
      write("DELETE", "/api/books/7", undefined, "?force=true"),
    ]);
  });

  it("tells a key that was left out from null, and no body from an empty one", async () => {
    serve(() => json({}));
    await api.POST("/review/{itemId}/resolve", { params: { path: { itemId: 1 } }, body: { action: "link", choice: undefined } });
    await api.POST("/review/{itemId}/resolve", { params: { path: { itemId: 1 } }, body: { action: "link", choice: null } });
    await api.POST("/hardcover/refresh");
    const [left, nulled, none] = writes();
    expect(left.body).toEqual({ action: "link" });
    expect(left.body).not.toHaveProperty("choice");
    expect(nulled.body).toEqual({ action: "link", choice: null });
    expect(none.body).toBeUndefined();
  });
});

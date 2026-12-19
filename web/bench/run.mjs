// Times the Library in real Safari: switching between Authors and Books, and
// scrolling Books. Started by scripts/bench-safari.sh; see docs/testing.md.
//
//   node bench/run.mjs [--engine safari|webkit] [--runs 5] [--trips 4]
//                      [--authors 300,1500] [--json file] <name>=<built UI folder>...
import { execFileSync, spawn } from "node:child_process";
import { readFile, writeFile } from "node:fs/promises";
import http from "node:http";
import { createServer } from "node:net";
import os from "node:os";
import path from "node:path";
import { parseArgs } from "node:util";
import { deflateSync, crc32 } from "node:zlib";
import { answer, COVERS, median, quantile, spread } from "./library.ts";

const { values: opt, positionals } = parseArgs({
  allowPositionals: true,
  options: {
    engine: { type: "string", default: "safari" },
    runs: { type: "string", default: "5" },
    trips: { type: "string", default: "4" },
    authors: { type: "string", default: "300,1500" },
    json: { type: "string" },
  },
});
const RUNS = Number(opt.runs);
const TRIPS = Number(opt.trips);
const SIZES = opt.authors.split(",").map(Number);
const builds = positionals.map((s) => {
  const i = s.indexOf("=");
  return { name: s.slice(0, i), dir: path.resolve(s.slice(i + 1)) };
});
if (!builds.length || positionals.some((s) => !s.includes("="))) throw new Error("give at least one <name>=<built UI folder>");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// ---- the server: the built UI and the made-up library ----

/** A 360 x 540 PNG (the size of the real thumbnails), different for each n. */
function picture(n) {
  const w = 360;
  const h = 540;
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let y = 0, o = 0; y < h; y++) {
    raw[o++] = 0;
    for (let x = 0; x < w; x++) {
      const grain = ((x * 73 + y * 151 + n * 37) % 23) - 11;
      raw[o++] = (60 + n * 29 + (x * 90) / w + grain) & 255;
      raw[o++] = (40 + n * 53 + (y * 90) / h + grain) & 255;
      raw[o++] = (80 + n * 17 + ((x + y) * 60) / (w + h) + grain) & 255;
    }
  }
  const chunk = (type, data) => {
    const body = Buffer.concat([Buffer.from(type, "latin1"), data]);
    const out = Buffer.alloc(body.length + 8);
    out.writeUInt32BE(data.length, 0);
    body.copy(out, 4);
    out.writeUInt32BE(crc32(body), body.length + 4);
    return out;
  };
  const head = Buffer.alloc(13);
  head.writeUInt32BE(w, 0);
  head.writeUInt32BE(h, 4);
  head[8] = 8; // bits per channel
  head[9] = 2; // RGB
  return Buffer.concat([Buffer.from("\x89PNG\r\n\x1a\n", "latin1"), chunk("IHDR", head), chunk("IDAT", deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}
const pictures = Array.from({ length: COVERS }, (_, n) => picture(n));
const TYPES = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2", ".png": "image/png", ".jpg": "image/jpeg", ".webp": "image/webp", ".json": "application/json" };

/** Serves one built UI with a library of `authors` authors on a free local port. */
async function serve(dir, authors) {
  const unknown = new Set();
  const json = new Map(); // answers are worked out once, so the first run is not slower
  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url, "http://127.0.0.1");
    const cover = /^\/api\/covers\/(\d+)$/.exec(url.pathname);
    if (cover) {
      res.writeHead(200, { "Content-Type": "image/png", "Cache-Control": "public, max-age=31536000, immutable" });
      return res.end(pictures[Number(cover[1])]);
    }
    if (url.pathname === "/api/events") {
      res.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-store" });
      return res.write(`id: 1\nevent: hello\ndata: {"version":"bench","lastEventId":1}\n\n`);
    }
    if (url.pathname.startsWith("/api/")) {
      if (!json.has(req.url)) {
        const body = req.method === "GET" ? answer(url, authors) : undefined;
        if (body === undefined) unknown.add(`${req.method} ${url.pathname}`);
        json.set(req.url, body ? { status: 200, body: JSON.stringify(body) } : { status: 404, body: '{"error":"not found"}' });
      }
      const a = json.get(req.url);
      res.writeHead(a.status, { "Content-Type": "application/json", "Cache-Control": "no-store" });
      return res.end(a.body);
    }
    const ext = path.extname(url.pathname);
    try {
      const body = await readFile(path.join(dir, ext ? path.normalize(url.pathname) : "index.html"));
      res.writeHead(200, { "Content-Type": TYPES[ext || ".html"] ?? "application/octet-stream" });
      res.end(body);
    } catch {
      // Safari looks for these icons by itself; the UI does not name them.
      if (!/^\/(apple-touch-icon|favicon\.ico)/.test(url.pathname)) unknown.add(`GET ${url.pathname}`);
      res.writeHead(404).end();
    }
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  return {
    base: `http://127.0.0.1:${server.address().port}`,
    unknown,
    close: () => {
      server.closeAllConnections();
      server.close();
    },
  };
}

// ---- the browsers: `open()` gives a fresh one with { go, run, close } ----

/** The Safari processes now running. The ones safaridriver starts carry --automation. */
function safaris() {
  return execFileSync("ps", ["-axo", "pid=,args="], { encoding: "utf8", maxBuffer: 1 << 26 })
    .split("\n")
    .map((l) => /^\s*(\d+)\s+\S*\/Safari\.app\/Contents\/MacOS\/Safari(\s.*)?$/.exec(l))
    .filter(Boolean)
    .map((m) => ({ pid: Number(m[1]), automation: /\s--automation(\s|$)/.test(m[2] ?? "") }));
}

/** safaridriver leaves its Safari running after the last session; this ends that one, never another. */
async function closeAutomation() {
  for (let i = 0; i < 50; i++) {
    const left = safaris().filter((p) => p.automation);
    if (!left.length) return;
    if (i === 0) for (const p of left) process.kill(p.pid, "SIGTERM");
    await sleep(100);
  }
  throw new Error("the automated Safari did not close");
}

async function safari() {
  if (process.platform !== "darwin") throw new Error("Safari needs a Mac");
  if (safaris().some((p) => !p.automation)) {
    throw new Error("Safari is open: quit it first. The benchmark never touches a Safari someone is using.");
  }
  await closeAutomation();
  const port = await new Promise((resolve) => {
    const s = createServer().listen(0, "127.0.0.1", () => {
      const p = s.address().port;
      s.close(() => resolve(p));
    });
  });
  // safaridriver needs the real home folder, which env.sh replaces.
  const driver = spawn("/usr/bin/safaridriver", ["-p", String(port)], { env: { ...process.env, HOME: os.userInfo().homedir }, stdio: "ignore" });
  process.on("exit", () => driver.kill());
  const call = async (method, p, body) => {
    const r = await fetch(`http://localhost:${port}${p}`, { method, headers: { "Content-Type": "application/json" }, body: body && JSON.stringify(body) });
    const { value } = await r.json();
    if (value?.error) throw new Error(`safaridriver ${p}: ${value.error}: ${value.message}`);
    return value;
  };
  for (let i = 0; ; i++) {
    try {
      await call("GET", "/status");
      break;
    } catch (e) {
      if (i > 50) throw e;
      await sleep(100);
    }
  }
  return {
    async open() {
      // Now and then Safari does not answer in time when a session opens.
      // Nothing is timed yet, so a second try with a new Safari is fair.
      const start = () => call("POST", "/session", { capabilities: { alwaysMatch: { browserName: "safari" } } });
      const s = await start().catch(async (e) => {
        console.error(`${e.message}\nopening Safari again`);
        await closeAutomation();
        return start();
      });
      const at = (p) => `/session/${s.sessionId}${p}`;
      const close = () => call("DELETE", at(""));
      try {
        await call("POST", at("/timeouts"), { script: 180_000, pageLoad: 30_000 });
        await call("POST", at("/window/rect"), { x: 0, y: 25, width: 1440, height: 900 });
      } catch (e) {
        await close();
        throw e;
      }
      return {
        version: s.capabilities.browserVersion,
        go: (url) => call("POST", at("/url"), { url }),
        async run(fn, arg) {
          const script = `const done = arguments[1]; (${fn})(arguments[0]).then((ok) => done({ ok }), (e) => done({ error: String(e) }));`;
          const r = await call("POST", at("/execute/async"), { script, args: [arg] });
          if (r.error) throw new Error(`in the page: ${r.error}`);
          return r.ok;
        },
        close,
      };
    },
    async stop() {
      driver.kill();
      await closeAutomation();
    },
  };
}

/** Playwright's headless WebKit: to try out the benchmark without a window. Its numbers are not Safari's. */
async function webkit() {
  const { webkit } = await import("@playwright/test");
  return {
    async open() {
      const b = await webkit.launch();
      const page = await b.newPage({ viewport: { width: 1440, height: 900 } });
      return { version: b.version(), go: (url) => page.goto(url), run: (fn, arg) => page.evaluate(fn, arg), close: () => b.close() };
    },
    stop() {},
  };
}

// ---- what runs in the page (sent as source: uses nothing from this file) ----

async function measure({ trips, authors }) {
  const frame = () => new Promise((r) => requestAnimationFrame(() => r(performance.now())));
  const wait = (ms) => new Promise((r) => setTimeout(r, ms));
  const painted = () => new Promise((r) => requestAnimationFrame(() => setTimeout(() => r(performance.now()), 0)));
  const until = async (what, ok) => {
    for (const t0 = performance.now(); !ok(); await frame()) if (performance.now() - t0 > 30_000) throw new Error(`no ${what} after 30 s`);
  };
  const tab = (href) => {
    const a = document.querySelector(`.lib-tabs a[href="${href}"]`);
    if (!a) throw new Error(`no tab ${href}`);
    return a;
  };
  const books = () => !!document.querySelector(".tile:not(.sk)") && !document.querySelector(".group");
  const people = () => !!document.querySelector(".group") && !document.querySelector(".tile");
  const inView = (el) => {
    const r = el.getBoundingClientRect();
    return r.bottom > 0 && r.top < innerHeight;
  };
  const coversIn = () => [...document.images].filter(inView).every((i) => i.complete);
  /** Waits until the covers on screen are there and the page has been idle for a moment. */
  const settle = async () => {
    await until("covers", coversIn);
    for (let calm = 0, last = await frame(); calm < 15; ) {
      const t = await frame();
      calm = t - last < 25 ? calm + 1 : 0;
      last = t;
    }
    await wait(150);
  };

  await until("books", books);
  if (document.visibilityState !== "visible") throw new Error("the window is not visible, so the browser holds frames back");
  await settle();
  const idle = [];
  for (let i = 0, last = await frame(); i < 60; i++) {
    const t = await frame();
    idle.push(t - last);
    last = t;
  }

  /**
   * Click to first painted frame of the other tab. Nothing else runs
   * meanwhile: React draws a long list in small slices, and a frame callback
   * between the slices could make the switch itself slower.
   */
  const switchTo = async (href, there) => {
    const shown = new Promise((resolve, reject) => {
      const mo = new MutationObserver(() => {
        if (!there()) return;
        mo.disconnect();
        clearTimeout(late);
        resolve();
      });
      const late = setTimeout(() => reject(new Error(`no ${href} after 30 s`)), 30_000);
      mo.observe(document.body, { childList: true, subtree: true });
    });
    const t0 = performance.now();
    tab(href).click();
    await shown;
    const ms = (await painted()) - t0;
    await settle();
    return { ms, elements: document.querySelectorAll("*").length };
  };
  /** The same switch with every frame watched (not timed): the longest frame until the page settled. */
  const longestFrame = async (href, there) => {
    let last = performance.now();
    let longest = 0;
    let on = true;
    tab(href).click();
    const watch = (async () => {
      while (on) {
        const t = await frame();
        longest = Math.max(longest, t - last);
        last = t;
      }
    })();
    await until(href, there);
    await settle();
    on = false;
    await watch;
    return longest;
  };
  const out = { idle, toAuthors: [], toBooks: [], scroll: [] };
  for (let i = 0; i < trips; i++) {
    out.toAuthors.push(await switchTo("/library/authors", people));
    if (!document.body.textContent.includes(`${authors.toLocaleString()} authors`)) throw new Error("not all authors are there");
    out.toBooks.push(await switchTo("/library", books));
  }

  out.longestToAuthors = await longestFrame("/library/authors", people);
  out.longestToBooks = await longestFrame("/library", books);

  // The same distance in every frame, so every build draws the same rows
  // however fast it is. A slower build shows longer frames, not fewer rows.
  const STEP = 100;
  const STEPS = 200;
  if (document.documentElement.scrollHeight - innerHeight < STEP * STEPS) throw new Error("too few books to scroll that far");
  scrollTo(0, 0);
  await settle();
  for (let i = 1, last = await frame(); i <= STEPS; i++) {
    scrollTo(0, i * STEP);
    const t = await frame();
    out.scroll.push(t - last);
    last = t;
  }
  if (Math.abs(scrollY - STEP * STEPS) > 1) throw new Error(`scrolled to ${scrollY}, not ${STEP * STEPS}`);
  return out;
}

// ---- the runs ----

const browser = await { safari, webkit }[opt.engine]();
const results = []; // one per build, size and run
let version;
try {
  for (let run = 0; run < RUNS; run++) {
    for (const authors of SIZES) {
      // Every other run goes the other way round, so a Mac that gets warmer
      // or busier over time does not favour one build.
      for (const b of run % 2 ? [...builds].reverse() : builds) {
        const server = await serve(b.dir, authors);
        let page;
        try {
          page = await browser.open();
          version = page.version;
          await page.go(`${server.base}/library`);
          const r = await page.run(measure, { trips: TRIPS, authors });
          if (server.unknown.size) throw new Error(`the UI asked for something bench/library.ts does not answer: ${[...server.unknown].join(", ")}`);
          if (median(r.idle) > 20) throw new Error(`the idle page only draws a frame every ${median(r.idle)} ms: is the window covered, or the Mac in low power mode?`);
          results.push({ build: b.name, authors, run: run + 1, ...r });
          console.error(`run ${run + 1}/${RUNS}  ${authors} authors  ${b.name}  to Authors ${r.toAuthors.map((x) => Math.round(x.ms)).join(", ")} ms`);
        } finally {
          await page?.close();
          server.close();
        }
      }
    }
  }
} finally {
  await browser.stop();
}

const machine = `${opt.engine === "safari" ? "Safari" : "Playwright WebKit (not Safari)"} ${version}, ${os.cpus()[0].model}, ${RUNS} runs, ${TRIPS} round trips each`;
if (opt.json) await writeFile(opt.json, JSON.stringify({ machine, results }, null, 1));

// Every run counts once (the median of its trips); the table shows the
// median run, and the fastest and slowest. The first visit to Authors also
// fetches the list, so it has its own line.
const line = (label, value) => {
  for (const authors of SIZES) {
    const cells = builds.map((b) => spread(results.filter((r) => r.build === b.name && r.authors === authors).map(value)));
    console.log(`| ${label} | ${authors.toLocaleString("en")} | ${cells.join(" | ")} |`);
  }
};
const of = (list, key) => median(list.map((x) => x[key]));
console.log(`\n${machine}\nMedian run (fastest to slowest run)\n`);
console.log(`| | Authors | ${builds.map((b) => b.name).join(" | ")} |\n|---|---|${builds.map(() => "---|").join("")}`);
line("First switch to Authors, ms", (r) => r.toAuthors[0].ms);
if (TRIPS > 1) line("Later switches to Authors, ms", (r) => of(r.toAuthors.slice(1), "ms"));
line("Switch back to Books, ms", (r) => of(r.toBooks, "ms"));
line("Longest frame, to Authors, ms", (r) => r.longestToAuthors);
line("Longest frame, to Books, ms", (r) => r.longestToBooks);
line("Elements on the Authors page", (r) => of(r.toAuthors, "elements"));
line("Scrolling Books: median frame, ms", (r) => median(r.scroll));
line("Scrolling Books: 95th percentile frame, ms", (r) => quantile(r.scroll, 0.95));
line("Scrolling Books: slowest frame, ms", (r) => Math.max(...r.scroll));
line("Scrolling Books: frames over 25 ms, of 200", (r) => r.scroll.filter((t) => t > 25).length);

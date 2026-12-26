// The web reader, a window of its own at /read/:bookId, without the app's top
// bar. The pages come from the engine (engine/); the bars and panels around
// them are files of their own. This window opens the book at its place,
// reports what is read (progress.ts) and holds what the parts share.
import { type CSSProperties, type MouseEvent, type PointerEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useParams } from "react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, API_ORIGIN, ApiError, unwrap } from "../api/client";
import { keys } from "../api/keys";
import { gone } from "../api/queryClient";
import { BottomBar } from "./BottomBar";
import { ContentsPanel } from "./ContentsPanel";
import { ReaderContext, type Panel, type Reader } from "./context";
import { createEngine } from "./engine";
import { HighlightLayer } from "./HighlightLayer";
import { ReaderIcon } from "./icons";
import { keyAction, type Press, swipeOf, tapZone } from "./input";
import { Dialog } from "./Panel";
import { bookPercent, chapterAt, minutesLeft, newSession, Outbox, type Places, type Shown, Tracker, type Unsent } from "./progress";
import { SearchPanel } from "./SearchPanel";
import { exitFullscreen, useFullscreen } from "./fullscreen";
import { lookOf, PHONE, THEMES, useSettings } from "./settings";
import { SettingsPanel } from "./SettingsPanel";
import { TopBar } from "./TopBar";
import type { Engine, Mark, PageInfo, Target } from "./types";
import { currentEntry, type ReaderBook, type View, ViewContext } from "./view";
import "./reader.css";

type Place = NonNullable<Places["place"]>;

export function ReaderWindow() {
  const bookId = Number(useParams().bookId);
  return <Reading key={bookId} bookId={bookId} />;
}

const NOWHERE: Places = { place: null, otherPlace: null, lookupMinutes: 5 };

/** Where the engine opens a place; the start for a chapter the file does not have (any more). */
function targetOf(book: ReaderBook, p: Place | null): Target {
  if (!p || !book.chapters.some((c) => c.file === p.file)) return { kind: "start" };
  return { kind: "place", file: p.file, span: p.span, ...(p.share !== null && { share: p.share }), from: p.from };
}

/** The page a lookup started on, to go back to. */
const backTo = (p: PageInfo): Target =>
  ({ kind: "place", file: p.file, span: p.firstSpan ?? "", share: (p.page - 1) / p.pages, from: "web" });

const shownOf = (p: PageInfo): Shown => ({ file: p.file, span: p.firstSpan ?? "", page: p.page, pages: p.pages });

const retry = (n: number, e: Error) => !gone(e) && n < 2;

function Reading({ bookId }: { bookId: number }) {
  const qc = useQueryClient();
  const [settings, change] = useSettings();
  const fullscreen = useFullscreen();
  const width = useWindowWidth();
  const look = lookOf(settings, width);
  const columns = look.columns;
  const lookRef = useRef(look);
  lookRef.current = look;

  const [engine, setEngine] = useState<Engine | null>(null);
  const engineRef = useRef<Engine | null>(null);
  const [page, setPage] = useState<PageInfo | null>(null);
  const pageRef = useRef<PageInfo | null>(null);
  const [panel, setPanel] = useState<Panel | null>(null);
  const [bars, setBars] = useState(true);
  /** Set while looking something up: the page to go back to. */
  const [home, setHomeState] = useState<PageInfo | null>(null);
  const homeRef = useRef<PageInfo | null>(null);
  const [offer, setOffer] = useState<Place | null>(null);
  const [dismissed, setDismissed] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [link, setLink] = useState<string | null>(null);
  const [finished, setFinished] = useState(false);
  /** The question about two places is still to be answered. */
  const asking = useRef(false);
  /** A lookup asked for meanwhile: it runs after the answer. */
  const held = useRef<Target | null>(null);
  /** The jump to the chosen place, so that a held lookup starts from there. */
  const moving = useRef<Promise<void> | undefined>(undefined);
  const [waiting, setWaiting] = useState(false);
  const [openError, setOpenError] = useState<string | null>(null);

  const setHome = useCallback((p: PageInfo | null) => {
    homeRef.current = p;
    setHomeState(p);
  }, []);

  // ---- marks ----

  const layers = useRef<Record<"highlights" | "search", Mark[]>>({ highlights: [], search: [] });
  const applyMarks = useCallback(() => engineRef.current?.setMarks([...layers.current.highlights, ...layers.current.search]), []);
  const setMarks = useCallback<Reader["setMarks"]>((layer, marks) => {
    layers.current[layer] = marks;
    applyMarks();
  }, [applyMarks]);

  // ---- reporting ----

  /** What this window reported itself, so that it is not offered back. */
  const own = useRef({ places: new Set<string>(), times: new Set<number>() });
  const answeredRef = useRef<(u: Unsent, places: Places) => void>(() => {});
  const [outbox] = useState(() => new Outbox((u, p) => answeredRef.current(u, p), (books) => setWaiting(books.includes(bookId))));
  const [tracker] = useState(
    () =>
      new Tracker(
        newSession(),
        (report) => {
          own.current.places.add(`${report.file}#${report.span}`);
          own.current.times.add(Math.floor(Date.parse(report.at) / 1000));
          outbox.add(bookId, report);
        },
        document.visibilityState !== "hidden",
      ),
  );

  // Reports that waited go out first, so that the place loaded knows them.
  const [sent, setSent] = useState(() => !outbox.list().some((u) => u.bookId === bookId));
  useEffect(() => {
    void outbox.flush().finally(() => setSent(true));
    return () => outbox.stop();
  }, [outbox]);

  const bookQuery = useQuery({
    queryKey: keys.readerBook(bookId),
    queryFn: async () => unwrap(await api.GET("/reader/{bookId}", { params: { path: { bookId } } })),
    retry,
  });
  const placesQuery = useQuery({
    queryKey: keys.readerPlace(bookId),
    enabled: sent,
    queryFn: async () => unwrap(await api.GET("/reader/{bookId}/place", { params: { path: { bookId } } })),
    staleTime: 0,
    refetchOnMount: "always",
    retry,
  });
  const book = bookQuery.data;
  const places = placesQuery.data;

  /** The places as they were when the book was opened. */
  const [start, setStart] = useState<Places | null>(null);
  /** The newest place this window knows of, as a time. */
  const handled = useRef(0);
  if (!start && places && placesQuery.isFetchedAfterMount) {
    handled.current = places.place ? Date.parse(places.place.at) : 0;
    setStart(places);
  }

  // ---- moving ----

  const endLookup = useCallback(() => {
    tracker.setLookup(false);
    setHome(null);
  }, [tracker, setHome]);

  const lookUp = useCallback((t: Target) => {
    const e = engineRef.current;
    const at = pageRef.current;
    if (!e || !at) return;
    if (window.innerWidth <= PHONE) setPanel(null);
    if (asking.current) {
      held.current = t;
      return;
    }
    void e.goTo(t).then((there) => {
      if (!there) return; // still on the old page, so still reading there
      if (!homeRef.current) setHome(at);
      tracker.setLookup(true);
      setOffer(null);
    });
  }, [tracker, setHome]);

  const openPanel = useCallback((p: Panel | null) => {
    setPanel(p);
    if (p) setBars(true);
  }, []);

  /** Goes to a place of the server's: nothing is reported until a page is turned. */
  const goThere = useCallback((p: Place | null) => {
    const e = engineRef.current;
    if (!e || !book) return;
    moving.current = e.goTo(targetOf(book, p)).then((there) => {
      if (!there) return;
      if (homeRef.current) endLookup();
      else tracker.jumped();
      setOffer(null);
    });
  }, [book, endLookup, tracker]);

  const turn = (by: 1 | -1) => (by > 0 ? engineRef.current?.next() : engineRef.current?.prev());

  /** A bar for selected text or a highlight is up: a tap or Escape is for it. */
  const barUp = () => !!document.querySelector(".hl-bar");

  const tapped = (x: number, width: number) => {
    if (barUp()) return;
    if (panel) return setPanel(null);
    const zone = tapZone(x, width);
    if (zone === "middle") setBars((on) => !on);
    else turn(zone === "next" ? 1 : -1);
  };

  const other = start ? (places?.otherPlace ?? null) : null;
  const asked = other && other.at !== dismissed && places?.place ? { newest: places.place, other } : null;
  asking.current = !!asked;
  const question = engine ? asked : null;

  // Answered or put away: now the lookup that had to wait, from the place chosen.
  const answered = !asked;
  useEffect(() => {
    if (!answered || !held.current) return;
    void Promise.resolve(moving.current).then(() => {
      const t = held.current;
      held.current = null;
      if (t) lookUp(t);
    });
  }, [answered, lookUp]);

  const key = (e: KeyboardEvent) => {
    const action = keyAction(e);
    if (!action || !engineRef.current) return;
    e.preventDefault();
    const at = pageRef.current;
    if (action === "fullscreen") {
      if (fullscreen.can) fullscreen.toggle();
    } else if (action === "escape") {
      if (panel) setPanel(null);
      else if (!barUp()) setBars((on) => !on);
    } else if (question) return;
    else if (action === "next") turn(1);
    else if (action === "prev") turn(-1);
    else if (at) {
      tracker.jumped();
      void engineRef.current.goTo(
        action === "home" ? { kind: "href", file: at.file } : { kind: "place", file: at.file, span: "", share: 0.999999, from: "web" },
      );
    }
  };

  const onPage = (info: PageInfo) => {
    const before = pageRef.current;
    pageRef.current = info;
    setPage(info);
    setOpenError(null);
    setLink(null);
    if (!info.atEnd) setFinished(false);
    if (info.cause === "turn") {
      tracker.turned(shownOf(info));
      setNotice(null);
      if (!panel) setBars(false);
    } else if (info.cause === "link") {
      // A footnote or the like: the way back is offered, the place stays.
      if (!homeRef.current && before) setHome(before);
      tracker.setLookup(true);
    }
  };

  // The engine lives longer than one render: it calls through this.
  const on = useRef({ onPage, key, tapped, turn, goError: (_message: string) => {} });
  on.current = {
    onPage,
    key,
    tapped,
    turn,
    goError: (message) => (pageRef.current ? setNotice(message) : setOpenError(message)),
  };

  const sha = book?.sha;
  const box = useRef<HTMLDivElement>(null);
  const bookRef = useRef(book);
  bookRef.current = book;
  const startRef = useRef(start);
  startRef.current = start;
  const opening = !!start;
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const b = bookRef.current;
    if (!b || !opening || !box.current) return;
    const url = (file: string) =>
      `${API_ORIGIN}/api/reader/${bookId}/files/${b.sha}/${file.split("/").map(encodeURIComponent).join("/")}`;
    const e = createEngine(box.current, { chapters: b.chapters, url }, lookRef.current);
    let open = false;
    e.on("page", (info) => {
      on.current.onPage(info);
      if (!open) {
        open = true;
        setEngine(e);
      }
    });
    e.on("tap", ({ x }) => on.current.tapped(x, box.current!.clientWidth));
    e.on("key", (k) => on.current.key(k));
    e.on("swipe", ({ by }) => on.current.turn(by));
    e.on("link", ({ url }) => setLink(url));
    e.on("error", ({ message }) => on.current.goError(message));
    e.on("select", () => {
      if (!e.selection()) return;
      setBars(false);
      setPanel(null);
    });
    engineRef.current = e;
    applyMarks();
    // A new file of the same book opens where the old one was.
    void e.goTo(pageRef.current ? backTo(pageRef.current) : targetOf(b, startRef.current!.place));
    return () => {
      engineRef.current = null;
      setEngine(null);
      e.destroy();
    };
  }, [bookId, sha, opening, attempt, applyMarks]);

  const lookKey = JSON.stringify(look);
  useEffect(() => engine?.setLook(lookRef.current), [engine, lookKey]);

  // ---- the server ----

  answeredRef.current = (u, answer) => {
    if (u.bookId !== bookId) return;
    qc.setQueryData(keys.readerPlace(bookId), answer);
    const p = answer.place;
    const r = u.report;
    // The server took the looked-up passage as the place: the lookup is over.
    if (r.lookup && homeRef.current && p && p.from === "web" && p.file === r.file && p.span === r.span && r.lookupSeconds >= answer.lookupMinutes * 60) {
      endLookup();
    }
  };

  // The place moved somewhere else while this window is open: offer it.
  useEffect(() => {
    const p = places?.place;
    if (!start || !p) return;
    const at = Date.parse(p.at);
    if (at <= handled.current) return;
    handled.current = at;
    if (p.from === "web" && (own.current.times.has(Math.floor(at / 1000)) || own.current.places.has(`${p.file}#${p.span}`))) return;
    const shown = pageRef.current;
    if (shown && shown.file === p.file && shown.firstSpan === p.span) return;
    setOffer(p);
  }, [places, start]);

  const choose = async (keep: "place" | "otherPlace") => {
    if (!question) return;
    const chosen = keep === "place" ? question.newest : question.other;
    try {
      const answer = unwrap(
        await api.POST("/reader/{bookId}/place/choose", {
          params: { path: { bookId } },
          body: { keep, otherAt: question.other.at },
        }),
      );
      handled.current = answer.place ? Date.parse(answer.place.at) : handled.current;
      qc.setQueryData(keys.readerPlace(bookId), answer);
      goThere(chosen);
    } catch (e) {
      // 409: the places changed meanwhile; ask again with the new ones.
      if (e instanceof ApiError && e.status === 409) void placesQuery.refetch();
      else {
        setDismissed(question.other.at);
        setNotice("The server did not answer. You will be asked again.");
        goThere(chosen);
      }
    }
  };

  // ---- the window ----

  const keyRef = useRef(key);
  keyRef.current = key;
  const refetchPlaces = placesQuery.refetch;
  useEffect(() => {
    const down = (e: KeyboardEvent) => keyRef.current(e);
    const seen = () => {
      const visible = document.visibilityState !== "hidden";
      tracker.setVisible(visible);
      if (visible) {
        void outbox.flush();
        void refetchPlaces();
      }
    };
    const leaving = () => tracker.setVisible(false);
    const online = () => void outbox.flush().then(() => refetchPlaces());
    window.addEventListener("keydown", down);
    document.addEventListener("visibilitychange", seen);
    window.addEventListener("pagehide", leaving);
    window.addEventListener("pageshow", seen);
    window.addEventListener("online", online);
    return () => {
      window.removeEventListener("keydown", down);
      document.removeEventListener("visibilitychange", seen);
      window.removeEventListener("pagehide", leaving);
      window.removeEventListener("pageshow", seen);
      window.removeEventListener("online", online);
      tracker.settle();
    };
  }, [tracker, outbox, refetchPlaces]);

  useEffect(() => {
    if (!notice) return;
    const t = setTimeout(() => setNotice(null), 8000);
    return () => clearTimeout(t);
  }, [notice]);

  const theme = THEMES[settings.paper];
  const openBook = settings.window === "book" && columns === 2;
  useWindowHead(book?.title, openBook ? theme.desk : theme.page, settings.paper === "dark");

  const close = useCallback(() => {
    tracker.settle();
    void exitFullscreen().catch(() => {});
    window.close();
    // A window the app did not open itself stays: go to the book instead.
    setTimeout(() => location.assign(`/books/${bookId}`), 200);
  }, [tracker, bookId]);

  const reader = useMemo<Reader>(
    () => ({ bookId, engine, panel, openPanel, lookUp, setMarks }),
    [bookId, engine, panel, openPanel, lookUp, setMarks],
  );

  // What is on the page, in words.
  const anchorPage = (id: string) => engineRef.current?.anchorPage(id) ?? null;
  const current = book && page ? currentEntry(book, page.file, page.page, anchorPage) : -1;
  const chapter = book?.contents[current]?.title ?? "";
  const percent = book && page ? bookPercent(book.chapters, page.file, page.page, page.pages, page.atEnd) : null;
  const homePercent = book && home ? bookPercent(book.chapters, home.file, home.page, home.pages, home.atEnd) : null;
  const view: View | null = book
    ? {
        book,
        page,
        width,
        columns,
        settings,
        change,
        barsShown: bars,
        current,
        percent,
        minutes: page ? minutesLeft(page.pages - page.page, columns, tracker.pace) : 0,
        close,
        fullscreen,
        home: homePercent === null ? null : homePercent / 100,
        seek: (at) => {
          const c = chapterAt(book.chapters, at);
          if (c) lookUp({ kind: "place", file: c.file, span: "", share: c.share, from: "web" });
        },
      }
    : null;

  // ---- taps and swipes beside the pages ----

  const press = useRef<Press | null>(null);
  const swiped = useRef(false);
  const beside = (e: MouseEvent<HTMLDivElement> | PointerEvent) => !(e.target as Element).closest("button, a, [data-reader-ui]");
  const clickBeside = (e: MouseEvent<HTMLDivElement>) => {
    if (swiped.current || !engine || !beside(e)) return;
    const r = e.currentTarget.getBoundingClientRect();
    tapped(e.clientX - r.left, r.width);
  };

  const missingBook = bookQuery.isError && !book;
  const placeFailed = placesQuery.isError && !start;

  return (
    <ReaderContext.Provider value={reader}>
      <div
        className="reader"
        data-paper={settings.paper}
        data-window={openBook ? "book" : "full"}
        data-columns={columns}
        data-bars={bars ? "on" : "off"}
        style={Object.fromEntries(Object.entries(theme).map(([k, v]) => [`--${k}`, v])) as CSSProperties}
        onClick={(e) => e.target === e.currentTarget && clickBeside(e)}
      >
        <div
          className="reader-book"
          onClick={clickBeside}
          onPointerDown={(e) => {
            swiped.current = false;
            press.current = e.pointerType === "mouse" || !beside(e) ? null : { x: e.clientX, y: e.clientY, at: e.timeStamp };
          }}
          onPointerUp={(e) => {
            const by = press.current && swipeOf(press.current, { x: e.clientX, y: e.clientY, at: e.timeStamp });
            press.current = null;
            if (by) {
              swiped.current = true;
              turn(by);
            }
          }}
        >
          <div className="reader-run reader-heads">
            {page && columns === 2 && <span>{book?.title}</span>}
            {page && <span>{chapter}</span>}
          </div>
          <div className="reader-box" ref={box} />
          <div className="reader-run reader-folios">
            {page && columns === 2 && (
              <>
                <span>{page.page * 2 - 1}</span>
                <span>{page.page * 2}</span>
              </>
            )}
            {page && columns === 1 && <span>{`${page.page} of ${page.pages}`}</span>}
          </div>
        </div>

        {!page && (
          <div className="reader-cover-all" data-reader-ui>
            {missingBook ? (
              <Problem
                text={
                  gone(bookQuery.error)
                    ? "This book cannot be read here: it has no KEPUB file yet, or it is no longer in the library."
                    : "The server did not answer."
                }
                retry={() => void bookQuery.refetch()}
                bookId={bookId}
              />
            ) : placeFailed ? (
              <Problem
                text="Your place in this book could not be loaded."
                retry={() => void placesQuery.refetch()}
                bookId={bookId}
              >
                <button type="button" className="reader-go" onClick={() => setStart(NOWHERE)}>
                  Open at the start
                </button>
              </Problem>
            ) : openError ? (
              <Problem
                text={openError}
                retry={() => {
                  setOpenError(null);
                  setAttempt((n) => n + 1);
                }}
                bookId={bookId}
              />
            ) : (
              <p className="reader-opening" role="status">
                Opening…
              </p>
            )}
          </div>
        )}

        {view && page && (
          <ViewContext.Provider value={view}>
            <TopBar />
            <BottomBar />
            <ContentsPanel />
            <SettingsPanel />
            <SearchPanel />
            <HighlightLayer />
          </ViewContext.Provider>
        )}

        {waiting && (
          <div className="reader-waiting" role="status">
            <ReaderIcon name="web" />
            <span>No connection. Your place is kept here and sent later.</span>
          </div>
        )}

        {page &&
          (notice ? (
            <Pill text={notice}>
              <button type="button" className="reader-go" onClick={() => setNotice(null)}>
                OK
              </button>
            </Pill>
          ) : link ? (
            <Pill text={hostOf(link)}>
              <button type="button" className="reader-go" onClick={() => setLink(null)}>
                Cancel
              </button>
              <a className="reader-go reader-primary" href={link} target="_blank" rel="noopener noreferrer" onClick={() => setLink(null)}>
                Open link
              </a>
            </Pill>
          ) : offer ? (
            <Pill text={`${offer.from === "kobo" ? "Your Kobo moved" : "Read on elsewhere"}${percentText(offer.percent, " to ")}`}>
              <button type="button" className="reader-go" onClick={() => setOffer(null)}>
                Stay
              </button>
              <button type="button" className="reader-go reader-primary" onClick={() => goThere(offer)}>
                Go there
              </button>
            </Pill>
          ) : home ? (
            <Pill
              text={
                <>
                  Looking<span className="reader-wide"> something</span> up
                </>
              }
            >
              <button
                type="button"
                className="reader-go"
                onClick={() => {
                  const h = homeRef.current;
                  setMarks("search", []);
                  if (h) void engineRef.current?.goTo(backTo(h)).then((there) => there && endLookup());
                }}
              >
                Back to your place
              </button>
              <button
                type="button"
                className="reader-go reader-primary"
                onClick={() => {
                  if (pageRef.current) tracker.readOn(shownOf(pageRef.current));
                  setHome(null);
                  setMarks("search", []);
                }}
              >
                {/* One element, or the button would swallow the space. */}
                <span>
                  Read on<span className="reader-wide"> from here</span>
                </span>
              </button>
            </Pill>
          ) : page.atEnd ? (
            finished ? (
              <Pill text="Finished.">
                <a className="reader-go reader-primary" href="/review">
                  Rate it in Review
                </a>
              </Pill>
            ) : (
              <Pill text="The end.">
                <button
                  type="button"
                  className="reader-go reader-primary"
                  onClick={() => {
                    tracker.finish(shownOf(page));
                    setFinished(true);
                  }}
                >
                  Finished
                </button>
              </Pill>
            )
          ) : null)}

        {question && book && (
          <Dialog label="Two places" onClose={() => setDismissed(question.other.at)}>
            <h3>{question.other.from === "kobo" ? "Your Kobo is further ahead" : "The web reader is further ahead"}</h3>
            <p>It was offline and has only now reported its place. Where do you want to read on?</p>
            <Choice book={book} place={question.other} pick={() => void choose("otherPlace")} />
            <Choice book={book} place={question.newest} pick={() => void choose("place")} />
          </Dialog>
        )}
      </div>
    </ReaderContext.Provider>
  );
}

const percentText = (percent: number | null, before: string) => (percent === null ? "" : `${before}${Math.round(percent)} %`);

const hostOf = (url: string) => {
  try {
    return new URL(url).host || url;
  } catch {
    return url;
  }
};

/** "today, 08:12", "yesterday, 22:40" or "14 Dec, 09:00". */
export function when(at: string, now = new Date()): string {
  const d = new Date(at);
  const time = d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
  const days = Math.round((new Date(now).setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 86_400_000);
  const day = days === 0 ? "today" : days === 1 ? "yesterday" : d.toLocaleDateString("en-GB", { day: "numeric", month: "short" });
  return `${day}, ${time}`;
}

function Choice({ book, place, pick }: { book: ReaderBook; place: Place; pick(): void }) {
  const chapter = book.contents[currentEntry(book, place.file, 0, () => 1)]?.title;
  return (
    <button type="button" className="reader-choice" onClick={pick}>
      <ReaderIcon name={place.from === "kobo" ? "ereader" : "web"} />
      <b>{place.from === "kobo" ? "Place on the Kobo" : "Place in this window"}</b>
      <small>{[chapter, when(place.at)].filter(Boolean).join(" · ")}</small>
      <strong>{percentText(place.percent, "")}</strong>
    </button>
  );
}

function Pill({ text, children }: { text: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="reader-pill reader-glass" data-reader-ui>
      <span role="status">{text}</span>
      {children}
    </div>
  );
}

function Problem({ text, retry, bookId, children }: { text: string; retry(): void; bookId: number; children?: React.ReactNode }) {
  return (
    <div className="reader-problem" role="alert">
      <p>{text}</p>
      <div>
        <button type="button" className="reader-go reader-primary" onClick={retry}>
          Try again
        </button>
        {children}
        <a className="reader-go" href={`/books/${bookId}`}>
          Go to the book page
        </a>
      </div>
    </div>
  );
}

function useWindowWidth(): number {
  const [width, setWidth] = useState(() => window.innerWidth);
  useEffect(() => {
    const resized = () => setWidth(window.innerWidth);
    window.addEventListener("resize", resized);
    return () => window.removeEventListener("resize", resized);
  }, []);
  return width;
}

/** The window's title and Safari's colours; the page may reach into the iPhone's corners. */
function useWindowHead(title: string | undefined, color: string, dark: boolean) {
  useEffect(() => {
    const meta = (name: string) => document.querySelector<HTMLMetaElement>(`meta[name="${name}"]`);
    const viewport = meta("viewport");
    const before = { title: document.title, viewport: viewport?.content ?? "" };
    viewport?.setAttribute("content", `${before.viewport}, viewport-fit=cover`);
    return () => {
      document.title = before.title;
      viewport?.setAttribute("content", before.viewport);
    };
  }, []);
  useEffect(() => {
    if (title) document.title = title;
  }, [title]);
  useEffect(() => {
    const theme = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]');
    const before = theme?.content ?? "";
    theme?.setAttribute("content", color);
    document.documentElement.style.colorScheme = dark ? "dark" : "light";
    // iOS colours the strip by the notch from the page's background (the reader
    // is no fixed layer, see reader.css), in Safari and in the Home Screen app.
    document.documentElement.style.background = color;
    document.body.style.background = color;
    return () => {
      theme?.setAttribute("content", before);
      document.documentElement.style.colorScheme = "";
      document.documentElement.style.background = "";
      document.body.style.background = "";
    };
  }, [color, dark]);
}

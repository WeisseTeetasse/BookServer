// The border between the page engine (web/src/reader/engine/, plain
// TypeScript) and the reader window around it. The engine shows one book in
// the box it is given; the desk, the fold and the bars are drawn around it.

/** A point in a chapter: a KEPUB sentence span and a UTF-16 offset in its text. */
export interface Spot { span: string; char: number }

/** A stretch of text in one chapter (`file`: its path in the book file). */
export interface TextRange { file: string; start: Spot; end: Spot }

export type Target =
  | { kind: "start" }
  // share: how far into the chapter, 0 to 1, for a chapter without sentence spans.
  | { kind: "place"; file: string; span: string; share?: number; from: "kobo" | "web" }
  | { kind: "range"; range: TextRange }
  | { kind: "href"; file: string; id?: string };

export interface PageInfo {
  file: string; firstSpan: string | null;
  /** The screen within the chapter, counted from 1, and how many there are. */
  page: number; pages: number; atEnd: boolean;
  /** Why this page is shown, so only a turn of the page counts as reading on. */
  cause: "turn" | "jump" | "link" | "layout";
}

export interface Mark { id: string; range: TextRange; style: "highlight" | "note" | "hit" }

export interface Engine {
  /** False if the page did not change: the chapter could not be had, or another move came first. */
  goTo(t: Target): Promise<boolean>;
  next(): void;
  prev(): void;
  setLook(l: Look): void;            // font, size, margins, line height, colours, columns
  setMarks(m: Mark[]): void;
  selection(): (TextRange & { text: string }) | null;
  clearSelection(): void;
  /** The screen (from 1) an anchor of the chapter shown is on; null if it has none such. */
  anchorPage(id: string): number | null;
  on<K extends keyof EngineEvents>(k: K, f: (e: EngineEvents[K]) => void): () => void;
  destroy(): void;
}

export interface EngineEvents {
  page: PageInfo; select: void; tap: { x: number; y: number };
  mark: { id: string }; link: { url: string }; error: { message: string };
  /** A key pressed with the focus on the page: it never reaches the window around it. */
  key: KeyboardEvent;
  /** A swipe on the page; 1 is on to the next page. */
  swipe: { by: 1 | -1 };
}

export interface Look {
  font: string | null;               // CSS font family; null: the book's own
  size: number;                      // px
  lineHeight: number;                // 1.45, 1.6 or 1.8
  margin: "narrow" | "normal" | "wide";
  columns: 1 | 2;
  colors: { page: string; ink: string; accent: string;
            highlight: string; hit: string; selection: string };
}

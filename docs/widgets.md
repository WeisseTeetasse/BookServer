# Home widgets

The home page (`web/src/pages/HomePage.tsx`) is the Vista landscape on top and
a board of widgets below. The person arranges the board with **Arrange**:
drag to reorder, S / M / L in a tile's toolbar for its width, the gear for
settings (list, max books, width), swapping and removing, and the tray at the
bottom to add widgets or drop them to put them away. Arrow keys on a tile's
grip move it, Shift + left/right change its width, Esc leaves arranging.

## Widths

Every widget on the grid is **small** (a third of the row), **medium** (half)
or **large** (the whole row), and **one row tall** (`ROW_SPAN` = 4
grid rows, about 360 px: one row of covers with titles). A wider widget shows
more books, never a taller one. Cover rows (`.strip`) reach the card's edges:
when the books don't all fit, one is cut off at the right edge and the row
scrolls sideways (a swipe, Shift + wheel with a mouse, or the keyboard: Tab goes
from book to book; a row with books that are no links takes the focus itself, for
the arrow keys). While arranging, `inert` keeps everything inside a widget from
being opened.

Rows are always full (`packRows` in `layout.ts`). A row takes the next widget
that still fits, also a later one if the next is too wide. The space left
over goes to the row's widest widget, so S+M is a third and two thirds; with
no single widest it is shared evenly, so S+S is two halves. A widget alone in
its row fills it.

A widget whose content needs more than that sets `minWidth` in its
definition: pixels for the whole tile, or a function of its options. Stats
needs 880 px when more than four figures are picked. Where the rules above
give it less, its neighbours give up columns, the widest first, down to a
third of the row (large never shrinks): small Stats next to a medium widget
is 5+7 columns on a 2200 px board, 6+6 on 1850 px and 8+4 on 1390 px. If
that is not enough, they don't share a row. The board works this out again
on every resize. On tablets and phones the board itself can be narrower than
`minWidth`; a widget with `narrowRows` then gets more grid rows than one
widget row, so it can stack what no longer fits side by side (`rowsFor`).
Stats shows all its figures there, two by two: six figures take 6 rows. This
is worked out on screen and never stored; the widget sees it as `size.h`.

On phones, while arranging, a finger scrolls the page: tiles are picked up by
the grip in their toolbar.

On a 6-column
board (tablets) small is half a row and medium or large a whole row; on
phones every widget is a whole row. Every widget must look right in every
width from a third up; use `@container (max-width: …)` in its CSS.

Widgets that show a row of items set `max: {}` in their definition (or
`max: { label: "Max quotes" }`) and read `maxOpt(opts)` (`widgets/types.ts`):
the settings popover then has a "Max books" field, saved as `opts.max`;
empty = as many as fit. `CoverStrip` takes it as `max`.

## Files

| Path | What |
|------|------|
| `web/src/widgets/registry.ts` | the list of widgets; one import and one entry per widget |
| `web/src/widgets/types.ts` | `WidgetDef` and `WidgetProps`, the contract with the board |
| `web/src/widgets/shared.tsx` | header, cover, cover strip, empty and loading states, `bookHref` |
| `web/src/widgets/<name>/` | one folder per widget (component, CSS, definition) |
| `web/src/api/home.ts` | hooks for widget data (`/home/*`, Hardcover lists and goals) |
| `server/internal/home` | what the widgets show: current reads, picks, stats, streak, goals |
| `web/src/home/Board.tsx` | grid, drag, resize, tray, FLIP animation |
| `web/src/home/layout.ts` | layout model, defaults, load and save |
| `web/src/home/Vista.tsx` | landscape and current book |
| `web/src/home/home.css` | all home styles, including the shared widget parts |

## Landscape colours

The landscape at the top takes its colours from the cover of the book shown.
The server works out each cover's main colours (`internal/palette`: k-means in
OKLab over the thumbnail, up to 5 colours, most prominent first) and returns
them as `coverPalette` on every book. A background worker fills them in at
start and after every `library` event, then sends a `library` "updated" event.
`web/src/home/sceneColors.ts` gives each part of the picture the hue of one
palette colour but keeps the picture's own lightness and a muted share of the
colour; grey covers keep the default warm scene. Changing book fades over.

## Layout storage

The layout is a UI preference, stored with the existing prefs API under the
key `web.home.layout` (`GET`/`PUT /api/prefs/web.home.layout`). Another UI
keeps its own layout under its own key. The value is:

```json
{
  "version": 3,
  "items": [
    { "id": "wmxox9qkj3qor", "type": "recent", "w": 8, "h": 4, "opts": { "max": 6 } },
    { "id": "wmxox9qkjeojl", "type": "hclist", "w": 4, "h": 4, "opts": { "source": "list:648670" } }
  ]
}
```

- Order is placement order. The board is a 12-column CSS grid filled by
  `packRows`, so there are no x/y coordinates; on narrow screens
  the same list packs into 6 or 2 columns.
- `w` is the chosen width: 4, 8 or 12 (small, medium, large). It is not the
  number of columns drawn (medium takes at least 6 of 12, see Widths). `h` is
  always 4 for grid widgets; only `place: "bottom"` widgets keep their own.
- `opts` are the widget's own settings.
- Unknown types are dropped when loading, sizes are snapped to the three
  widths, and a single-use widget appears once. Renamed types are moved over
  (`RENAMED` in `layout.ts`: `upnext` became `hclist`).
- Version 3 since widget widths. A version 2 layout is upgraded in place the
  first time it loads (widths snapped to the nearest of 4/8/12, heights to one
  row, Up next widgets become Hardcover list widgets showing the same list);
  a version 1 layout is replaced by the default.
- Saves are debounced (300 ms) and optimistic. A `prefs` event from another
  tab replaces the layout unless there are unsaved local changes. A copy in
  localStorage paints the board before the server answers.
- Saves go one at a time. A failed save stays on screen and in localStorage
  (`bookserver:web.home.layout.draft`, with the server layout it was made
  from), is retried by itself (5 s, 15 s, 30 s, then every minute, and at
  once when the browser is back online), and Home says it is not saved yet
  ("Save now" / "Undo my changes"). If the layout changes elsewhere
  meanwhile, nothing is overwritten: "Keep this one" or "Use the other one".
  After a reload, a draft is sent again when the server still has the layout
  it was made from, forgotten when the server already has it, and asked
  about otherwise. A drag the browser cancels (pointercancel) is not a drop:
  the board goes back to how it was and nothing is saved.

## The widgets

Chosen by the owner on 2026-12-16. `type` is stored in layouts: never rename.

| type | Name | Data (API) | Settings |
|------|------|------------|----------|
| `nowreading` | Now reading | `GET /home/reading` | – |
| `hclist` | Hardcover list (was `upnext`, Up next) | `GET /home/hardcover-lists` (the choices), `GET /home/hardcover-list?source&limit` (books; `libraryBook` when owned, else only listed with the Hardcover cover) | which list: Want to read or any own/followed Hardcover list (automatic: a list called "Up next", else the first own list, else Want to read); max books. Several allowed. |
| `recent` | Recently added | `GET /books?sort=added` | max books |
| `stats` | Stats | `GET /home/stats` | which figures: pages per day, books per month, pace against goal, reading time, finish time, top author (all on by default), this year, average rating |
| `goals` | Reading goal | `GET /hardcover/goals` | – |
| `streak` | Reading streak | `GET /home/streak?weeks=53` | – |
| `review` | Review queue | `GET /review` | – |
| `uploads` | Uploads | jobs (`import`, `kepubify`) + uploads still sending; "Add books" uses `POST /uploads` | – |
| `rediscover` | Rediscover | `GET /home/rediscover?count&offset` | one, three or five books |
| `onthisday` | This day last year | `GET /home/on-this-day?yearsAgo` | 1, 2, 3, 5 or 10 years back |
| `year` | Year in covers | `GET /home/finished?year` | this year or last year |
| `highlights` | Highlights | `GET /highlights/widget?mode=` (server picks; key under `["highlights"]`, refreshed by `highlights` and `library` events) | mode: quote of the day (default; same all day, starred 4x as likely, "Another" = random pick until reload), latest highlights, from what you're reading, highlight stats; max quotes for the two lists (was a 3 or 5 count, moved over by `upgrade`) |
| `library` | Library | `GET /books` (the `/library` cover grid) | sort (default Random: a new shuffle per visit) and status, set from its own bar |
| `shelf`, `activity`, `glance` | Shelf, Activity, At a glance | from Phase 1 | in the tray, not on the default board |

The default board (`DEFAULT_LAYOUT` in `web/src/home/layout.ts`) holds the
chosen set with the library last. Layouts are `version: 3` (see above for
how older versions are upgraded or replaced).

## Settings per widget

Each widget on the board is an instance with its own `opts`, saved on the
server as part of the layout (`web.home.layout`), so every browser shows the
same. The gear opens the settings popover (`web/src/home/SettingsPopover.tsx`):

- `choices` in the definition: simple selects, drawn by the board.
- `Settings`: a component of the widget's own (e.g. the Hardcover list
  picker in `hclist/HardcoverList.tsx`, the figure checkboxes in `stats/Stats.tsx`).
  It gets `opts` and `setOpts`; it may read the API through hooks.
- A widget can also change its own options (`setOpts` in its props), as the
  library's sort and status chips do.

`multi: true` widgets can be on the board several times with different
settings (two Hardcover list widgets for two lists, Stats with different figures).

## Live refresh

Widgets never poll. Their queries use keys the event stream already
refreshes (`web/src/api/events.ts`):

| Key prefix | Refreshed by | Used for |
|------------|--------------|----------|
| `["books", …]` | `library` events; also `hardcover` events for `["books", "home"]` | book lists, everything under `/home/*` |
| `["hardcover", …]` | `hardcover` events | lists, goals |
| `["review"]` | `review` events | review queue |
| `["jobs"]` | `job` events (patched in place) | uploads, activity |

Hooks for widget data live in `web/src/api/home.ts`. A new endpoint whose
data changes with the library goes under `["books", "home", …]` and needs no
event of its own.

## Reading history

Stats and the streak need to know what was read on which day. The
`reading_log` table (migration `20261216180000_reading_log.sql`) gets:

- **library** rows from triggers on `kobo_reading` (migration
  `20261218190500_reading_log_kobo.sql`): a Kobo report with a higher
  progress than the one before, and more reading minutes, while the book is
  Reading. A look into another book counts nowhere until it turns out to be
  reading; then that day is added, with the pages estimated from the minutes
  after a jump (`estimated`, architecture.md, "Looks"). The first report
  of a book that was read before is not a step. A step starts at
  the furthest point logged in this reading or taken over from Hardcover
  (`20261219220000_reading_log_furthest.sql`), so going back and returning
  adds no pages. Marking a book
  read or taking a value over from Hardcover writes nothing (owner,
  2026-12-18: marking 40 books read showed as 3,000 pages a day). Pages =
  progress step × the book's page count (the library's, else the Hardcover
  edition's); without a page count the day still counts as read.
- **hardcover** rows copied from the Hardcover reading journal, which
  reaches back before BookServer, without books marked read and catch-ups
  (see [hardcover.md](hardcover.md)).

A Kobo step pushed to Hardcover is journaled there too, so `internal/home`
counts each book and day once, taking the larger side (an estimate wins over
the journal, which has the jump).

Books finished per year and month are counted by finish date as Hardcover
has them (as its reading goal counts), plus library reads of books not on
the Hardcover shelves. Read books without a finish date count nowhere.
Pages this year are the page counts of those books, not the Kobo steps. Pace
compares the current Hardcover goal with an even pace from its start to its end date.

Reading time a day is this year's Kobo minutes over the days since the first
day of the year that has any, so a Kobo connected late is not averaged over
the whole year. Finish time looks at this year's finished books that have a
start date and counts both the first and the last day, like the book page.
Top author ranks by books finished this year, then by their pages; every
co-author counts.

Server code: `internal/home` (what the widgets show, read only) and its
handlers in `internal/api/home.go`.

## Adding a widget

1. **Data first.** If the widget needs anything computed (counts, a pick, a
   figure), add an endpoint under `/home/…` in `api/openapi.yaml` (the "Home
   widgets" block), run `scripts/gen.sh`, implement it in `internal/home`
   and a handler in `internal/api/home.go`. No business logic in the widget.
2. **A hook** in `web/src/api/home.ts`, with a key under `["books", "home", …]`
   (or `["hardcover", …]`) so it refreshes live (see above).
3. **A folder** `web/src/widgets/<name>/` with the component, its CSS and the
   definition:

   ```tsx
   import { useHardcoverList, useHardcoverLists } from "../../api/home";
   import { defineWidget, type WidgetProps } from "../types";
   import { WidgetEmpty, WidgetHeader, WidgetLoading } from "../shared";
   import "./mywidget.css";

   type Opts = { listId: number };

   function MyWidget({ opts, size, arranging }: WidgetProps<Opts>) {
     const { data, isPending } = useHardcoverList(opts.listId);
     if (isPending) return <WidgetLoading />;
     return (
       <>
         <WidgetHeader icon="list" title={data?.name ?? "My widget"} />
         {/* … fill the space; links get tabIndex={arranging ? -1 : 0} */}
       </>
     );
   }

   function Pick({ opts, setOpts }: { opts: Opts; setOpts: (p: Partial<Opts>) => void }) {
     const lists = useHardcoverLists();
     return (
       <label>
         List
         <select value={opts.listId} onChange={(e) => setOpts({ listId: Number(e.target.value) })}>
           {lists.data?.map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
         </select>
       </label>
     );
   }

   export default defineWidget<Opts>({
     type: "mywidget",          // stored in layouts: never rename
     name: "My widget",
     desc: "One line for the widget tray",
     icon: "list",              // a name from components/Icon.tsx (add one there if needed)
     size: { w: 4, h: 4 },      // w: 4, 8 or 12 (small, medium, large); h is always 4
     max: {},                   // optional: a "Max books" setting (opts.max)
     minWidth: 600,             // optional: px the tile needs, see Widths
     multi: true,               // optional: several on one board
     defaults: { listId: 0 },
     Settings: Pick,            // optional; or `choices` for simple selects
     title: (o) => "My widget", // optional: name of this instance in tools and settings
     Component: MyWidget,
   });
   ```

4. Add it to `web/src/widgets/registry.ts` (one import, one entry; the order
   is the tray's order).
5. Optional: put it in `DEFAULT_LAYOUT` (`web/src/home/layout.ts`).

Rules:

- Read data only through hooks in `web/src/api/`. If a widget needs a
  computed value, add it to the API.
- Fill the space you get. `.w-body` is a CSS size container, so use
  `@container (max-height: …)` / `(max-width: …)` to adapt; `size` in props
  gives the cell count when layout logic needs it (e.g. how many items fit).
- Loading, empty and failed are three different things: `WidgetLoading`
  while the first fetch runs, `WidgetError` (with its Try again button) when
  `failed(query)` says the server answered with an error and nothing is
  cached, and `WidgetEmpty` only when the answer really is empty.
- Don't handle clicks while `arranging` is true (the board already blocks
  pointer events on widget bodies then); take links out of the tab order.
- Styles go in a CSS file in the widget's folder, with class names of the
  widget's own prefix; shared parts (`.wh`, `.strip`, `.bc`, `.w-empty`) are
  in `web/src/home/home.css`.
- `place: "bottom"` keeps a widget after the grid, full width and as tall as
  its content (at least `size.h` rows); it is not dragged or resized. The
  library uses it so scrolling down past the widgets shows the whole library.

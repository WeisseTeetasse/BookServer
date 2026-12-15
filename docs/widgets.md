# Home widgets

The home page (`web/src/pages/HomePage.tsx`) is the Vista landscape on top and
a board of widgets below. The person arranges the board with **Arrange**:
drag to reorder, pull the corner to resize, the gear for settings, size
presets, swapping and removing, and the tray at the bottom to add widgets or
drop them to put them away. Arrow keys on a tile's grip move it, Shift + arrows
resize it, Esc leaves arranging.

## Files

| Path | What |
|------|------|
| `web/src/widgets/registry.ts` | the list of widgets; one import and one entry per widget |
| `web/src/widgets/types.ts` | `WidgetDef` and `WidgetProps`, the contract with the board |
| `web/src/widgets/shared.tsx` | header, cover, cover strip, empty and loading states, `bookHref` |
| `web/src/widgets/<name>/` | one folder per widget |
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
  "version": 1,
  "items": [
    { "id": "wmxox9qkj3qor", "type": "recent", "w": 8, "h": 4, "opts": {} },
    { "id": "wmxox9qkjeojl", "type": "shelf", "w": 6, "h": 3, "opts": { "status": "want" } }
  ]
}
```

- Order is placement order. The board is a 12-column CSS grid with
  `grid-auto-flow: dense`, so there are no x/y coordinates; on narrow screens
  the same list packs into 6 or 2 columns.
- `w` is columns out of 12, `h` rows of about 76 px.
- `opts` are the widget's own settings.
- Unknown types are dropped when loading, sizes are clamped to the widget's
  limits, and a single-use widget appears once.
- Saves are debounced (300 ms) and optimistic. A `prefs` event from another
  tab replaces the layout unless there are unsaved local changes. A copy in
  localStorage paints the board before the server answers.

## Adding a widget

1. Make a folder, e.g. `web/src/widgets/upnext/`, with a component and its
   definition:

   ```tsx
   import { useBooks } from "../../api/hooks";
   import { defineWidget, type WidgetProps } from "../types";
   import { CoverStrip, WidgetHeader } from "../shared";

   type Opts = { listId: string };

   function UpNext({ opts, size }: WidgetProps<Opts>) {
     const { data } = useSomething(opts.listId); // data only through api/hooks.ts
     return (
       <>
         <WidgetHeader icon="books" title="Up next" />
         {/* … */}
       </>
     );
   }

   export default defineWidget<Opts>({
     type: "upnext",              // stored in layouts: never rename
     name: "Up next",
     desc: "Books from a Hardcover list",
     icon: "books",
     size: { w: 4, h: 4, minW: 3, minH: 3 },
     defaults: { listId: "" },
     Settings: ListPicker,        // optional custom settings UI; or `choices` for simple selects
     Component: UpNext,
   });
   ```

2. Add it to `web/src/widgets/registry.ts` (import plus one entry).
3. Optional: add it to `DEFAULT_LAYOUT` in `web/src/home/layout.ts`.

Rules:

- Read data only through hooks in `web/src/api/hooks.ts`. If a widget needs a
  computed value (counts, goals, stats), add it to the API; no business logic
  in the widget.
- Fill the space you get. `.w-body` is a CSS size container, so use
  `@container (max-height: …)` / `(max-width: …)` to adapt; `size` in props
  gives the cell count when layout logic needs it.
- Don't handle clicks while `arranging` is true (the board already blocks
  pointer events on widget bodies then).
- Styles for a widget go in `web/src/home/home.css` under a comment with its
  name, or in a CSS file imported by the widget.
- `multi: true` lets the board hold several; give them a `title(opts)` so the
  tools and settings name each one.

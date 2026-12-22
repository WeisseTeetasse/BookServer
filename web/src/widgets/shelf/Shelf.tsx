import type { ReadingStatus } from "../../api/client";
import { useBooks } from "../../api/hooks";
import { gone } from "../../api/queryClient";
import { useShelf, useShelves } from "../../api/shelves";
import { defineWidget, maxOpt, type WidgetProps } from "../types";
import { CoverStrip, MoreLink, WidgetEmpty, WidgetHeader, WidgetLoading, failed, WidgetError } from "../shared";

// A row of covers: one reading status, or one of your shelves (feat/shelves).
// shelfId 0 means "show the status"; shelfName is only kept for the title.
type ShelfOpts = { status: ReadingStatus; shelfId: number; shelfName?: string; max?: number };

const LABELS: Record<ReadingStatus, string> = {
  want: "Want to read",
  reading: "Reading",
  read: "Read",
  dnf: "Put aside",
};

const EMPTY: Record<ReadingStatus, string> = {
  want: "Books you have not started show up here.",
  reading: "Books you are reading show up here.",
  read: "Books you finish show up here.",
  dnf: "Books you put aside show up here.",
};

function Shelf(props: WidgetProps<ShelfOpts>) {
  return props.opts.shelfId ? <UserShelf id={Number(props.opts.shelfId)} max={maxOpt(props.opts)} /> : <StatusShelf {...props} />;
}

function StatusShelf({ opts }: WidgetProps<ShelfOpts>) {
  const status = opts.status in LABELS ? opts.status : "want";
  const max = maxOpt(opts);
  const q = useBooks({ status, sort: "added", order: "desc", limit: max || 30 });
  const { data, isPending } = q;
  return (
    <>
      <WidgetHeader icon="shelf" title={LABELS[status]}>
        {data && data.total > 0 && <MoreLink to={`/library?status=${status}`}>{data.total}</MoreLink>}
      </WidgetHeader>
      {isPending ? (
        <WidgetLoading />
      ) : failed(q) ? (
        <WidgetError onRetry={q.refetch} />
      ) : data && data.items.length > 0 ? (
        <CoverStrip books={data.items} max={max} />
      ) : (
        <WidgetEmpty title="Nothing here yet">{EMPTY[status]}</WidgetEmpty>
      )}
    </>
  );
}

function UserShelf({ id, max }: { id: number; max: number }) {
  const shelf = useShelf(id);
  const s = shelf.data;
  const q = useBooks({ shelfId: id, sort: s?.sort, order: s?.order, limit: max || 30 });
  const { data, isPending } = q;
  if (shelf.isError && gone(shelf.error)) {
    return (
      <>
        <WidgetHeader icon="shelf" title="Shelf" />
        <WidgetEmpty title="This shelf is gone">Pick another one in the widget’s settings.</WidgetEmpty>
      </>
    );
  }
  return (
    <>
      <WidgetHeader icon={s?.kind === "smart" ? "sparkle" : "shelf"} title={s?.name ?? " "}>
        {data && data.total > 0 && <MoreLink to={`/shelves/${id}`}>{data.total}</MoreLink>}
      </WidgetHeader>
      {failed(shelf) || failed(q) ? (
        <WidgetError onRetry={() => Promise.all([shelf, q].filter(failed).map((x) => x.refetch()))} />
      ) : isPending || !s ? (
        <WidgetLoading />
      ) : data && data.items.length > 0 ? (
        <CoverStrip books={data.items} max={max} />
      ) : (
        <WidgetEmpty title="An empty shelf">
          {s.kind === "smart" ? "Books matching this shelf show up here." : "Books you put on this shelf show up here."}
        </WidgetEmpty>
      )}
    </>
  );
}

/** Pick a reading status or one of your shelves. */
function Settings({ opts, setOpts }: { opts: ShelfOpts; setOpts: (p: Partial<ShelfOpts>) => void }) {
  const shelves = useShelves();
  const value = opts.shelfId ? `shelf:${opts.shelfId}` : `status:${opts.status}`;
  return (
    <label className="w-pop-row">
      <span>Show</span>
      <select
        value={value}
        onChange={(e) => {
          const [kind, v] = e.target.value.split(":");
          if (kind === "shelf") {
            const s = shelves.data?.items.find((x) => x.id === Number(v));
            setOpts({ shelfId: Number(v), shelfName: s?.name });
          } else {
            setOpts({ shelfId: 0, shelfName: undefined, status: v as ReadingStatus });
          }
        }}
      >
        <optgroup label="Reading status">
          {(Object.keys(LABELS) as ReadingStatus[]).map((s) => (
            <option key={s} value={`status:${s}`}>
              {LABELS[s]}
            </option>
          ))}
        </optgroup>
        {(shelves.data?.items.length ?? 0) > 0 && (
          <optgroup label="Your shelves">
            {shelves.data!.items.map((s) => (
              <option key={s.id} value={`shelf:${s.id}`}>
                {s.name}
              </option>
            ))}
          </optgroup>
        )}
      </select>
    </label>
  );
}

export default defineWidget<ShelfOpts>({
  type: "shelf",
  name: "Shelf",
  desc: "Covers from a reading status or one of your shelves",
  icon: "shelf",
  size: { w: 8, h: 4 },
  multi: true,
  max: {},
  defaults: { status: "want", shelfId: 0 },
  Settings,
  title: (o) => (o.shelfId ? (o.shelfName ?? "Shelf") : (LABELS[o.status] ?? "Shelf")),
  Component: Shelf,
});

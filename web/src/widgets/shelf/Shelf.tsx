import type { ReadingStatus } from "../../api/client";
import { useBooks } from "../../api/hooks";
import { defineWidget, type WidgetProps } from "../types";
import { CoverStrip, MoreLink, WidgetEmpty, WidgetHeader, WidgetLoading } from "../shared";

type ShelfOpts = { status: ReadingStatus };

const LABELS: Record<ReadingStatus, string> = {
  reading: "Reading",
  want: "Want to read",
  read: "Finished",
  dnf: "Put aside",
  unread: "Not started",
};

const EMPTY: Record<ReadingStatus, string> = {
  reading: "Books you are reading show up here.",
  want: "Books you mark as want to read show up here.",
  read: "Books you finish show up here.",
  dnf: "Books you put aside show up here.",
  unread: "Books you have not started show up here.",
};

function Shelf({ opts }: WidgetProps<ShelfOpts>) {
  const status = opts.status in LABELS ? opts.status : "want";
  const { data, isPending } = useBooks({ status, sort: "added", order: "desc", limit: 30 });
  return (
    <>
      <WidgetHeader icon="shelf" title={LABELS[status]}>
        {data && data.total > 0 && <MoreLink to="/library">{data.total}</MoreLink>}
      </WidgetHeader>
      {isPending ? (
        <WidgetLoading />
      ) : data && data.items.length > 0 ? (
        <CoverStrip books={data.items} />
      ) : (
        <WidgetEmpty title="Nothing here yet">{EMPTY[status]}</WidgetEmpty>
      )}
    </>
  );
}

export default defineWidget<ShelfOpts>({
  type: "shelf",
  name: "Shelf",
  desc: "Covers of books by reading status",
  icon: "shelf",
  size: { w: 6, h: 3, minW: 3, minH: 3 },
  multi: true,
  defaults: { status: "want" },
  choices: [
    {
      key: "status",
      label: "Show",
      choices: (Object.keys(LABELS) as ReadingStatus[]).map((value) => ({ value, label: LABELS[value] })),
    },
  ],
  title: (o) => LABELS[o.status] ?? "Shelf",
  Component: Shelf,
});

import { useBooks } from "../../api/hooks";
import { defineWidget, type WidgetProps } from "../types";
import { CoverStrip, MoreLink, WidgetEmpty, WidgetHeader, WidgetLoading } from "../shared";

function RecentlyAdded(_: WidgetProps) {
  const { data, isPending } = useBooks({ sort: "added", order: "desc", limit: 30 });
  return (
    <>
      <WidgetHeader icon="sparkle" title="Recently added">
        {data && data.total > 0 && <MoreLink to="/library">{data.total} books</MoreLink>}
      </WidgetHeader>
      {isPending ? (
        <WidgetLoading />
      ) : data && data.items.length > 0 ? (
        <CoverStrip books={data.items} />
      ) : (
        <WidgetEmpty icon="books" title="No books yet">
          New books show up here as soon as they are imported.
        </WidgetEmpty>
      )}
    </>
  );
}

export default defineWidget({
  type: "recent",
  name: "Recently added",
  desc: "The newest books in your library",
  icon: "sparkle",
  size: { w: 8, h: 4, minW: 3, minH: 3 },
  Component: RecentlyAdded,
});

// The series page's own sorts.
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import { SeriesPage } from "./GroupPage";
import { page } from "../test/data";
import { json, noAnswer, sent, serve } from "../test/http";
import { renderAt } from "../test/render";

it("sorts a series by year from the oldest book on, and reverses on request", async () => {
  serve((r) => {
    if (r.path === "/api/series/3") return json({ id: 3, name: "Harbour Saga", authors: [], covers: [], bookCount: 1, readCount: 0 });
    if (r.path === "/api/library/counts") return json({ total: 1, status: { want: 1, reading: 0, read: 0, dnf: 0 } });
    if (r.path === "/api/books") return json(page([]));
    return noAnswer(r);
  });
  const { router } = renderAt(<SeriesPage />, { path: "/series/:seriesId", url: "/series/3" });
  const asked = () => Object.fromEntries(sent("GET", "/api/books").at(-1)?.query ?? []);
  const sort = await screen.findByRole("combobox", { name: "Sort by" });
  await userEvent.selectOptions(sort, "published");
  await waitFor(() => expect(asked()).toMatchObject({ sort: "published", order: "asc" }));
  await userEvent.click(screen.getByRole("button", { name: "Reverse order" }));
  await waitFor(() => expect(asked()).toMatchObject({ sort: "published", order: "desc" }));
  expect(router.state.location.search).toBe("?sort=published&order=desc");
  await userEvent.selectOptions(sort, "added");
  await waitFor(() => expect(asked()).toMatchObject({ sort: "added", order: "desc" }));
  expect(router.state.location.search).toBe("?sort=added");
});

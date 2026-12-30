import { createBrowserRouter } from "react-router";
import { Shell } from "./components/Shell";
import { HomePage } from "./pages/HomePage";
import { LibraryPage } from "./library/LibraryPage";
import { BookPage } from "./library/BookPage";
import { AuthorPage, SeriesPage } from "./library/GroupPage";
import { JobsPage } from "./pages/JobsPage";
import { ReviewPage } from "./review/ReviewPage";
import { HardcoverSyncPage } from "./settings/HardcoverSyncPage";
import { NotFoundPage } from "./pages/NotFoundPage";
import { KoboPage } from "./pages/KoboPage";
import { ShelfPage } from "./library/ShelvesPage";
import { Navigate } from "react-router";
import { HighlightsPage } from "./highlights/HighlightsPage";
import { LogPage } from "./activity/LogPage";
import { loadPart, PartFailed } from "./components/part";
import { ServerPage } from "./settings/ServerPage";
import { MoveTo, SettingsLayout } from "./settings/SettingsLayout";

/** The Stats pages, a part of their own that loads with the first one opened. */
const stats = (path: string, page: keyof typeof import("./stats/StatsRoutes")) => ({
  path,
  lazy: async () => ({ Component: (await loadPart(() => import("./stats/StatsRoutes"), path))[page] }),
});

export const router = createBrowserRouter([
  // The web reader: a window of its own, loaded only when one opens.
  {
    path: "/read/:bookId",
    lazy: async () => ({ Component: (await import("./reader/ReaderWindow")).ReaderWindow }),
    hydrateFallbackElement: <div className="reader" />,
  },
  {
    element: <Shell />,
    children: [
      { path: "/", element: <HomePage /> },
      { path: "/library", element: <LibraryPage tab="books" /> },
      { path: "/library/authors", element: <LibraryPage tab="authors" /> },
      { path: "/library/series", element: <LibraryPage tab="series" /> },
      { path: "/library/shelves", element: <LibraryPage tab="shelves" /> },
      { path: "/shelves", element: <Navigate to="/library/shelves" replace /> },
      { path: "/shelves/:shelfId", element: <ShelfPage /> },
      { path: "/books/:bookId", element: <BookPage /> },
      { path: "/authors/:authorId", element: <AuthorPage /> },
      { path: "/series/:seriesId", element: <SeriesPage /> },
      { path: "/review", element: <ReviewPage /> },
      { path: "/highlights", element: <HighlightsPage /> },
      {
        errorElement: <PartFailed what="The Stats pages" />,
        children: [
          stats("/stats", "MonthPage"),
          stats("/stats/recap", "RecapPage"),
          stats("/stats/year", "YearPage"),
          stats("/stats/habits", "HabitsPage"),
          stats("/stats/books", "BooksPage"),
          stats("/stats/taste", "TastePage"),
          stats("/stats/goal", "GoalPage"),
        ],
      },
      {
        path: "/settings",
        element: <SettingsLayout />,
        children: [
          { index: true, element: <Navigate to="/settings/kobo" replace /> },
          { path: "kobo", element: <KoboPage /> },
          { path: "hardcover", element: <HardcoverSyncPage /> },
          { path: "sync", element: <Navigate to="/settings/hardcover" replace /> },
          { path: "jobs", element: <JobsPage /> },
          { path: "activity", element: <LogPage /> },
          { path: "server", element: <ServerPage /> },
          // Activity used to hold both, with the log at /settings/log.
          { path: "log", element: <MoveTo path="/settings/activity" /> },
        ],
      },
      // Old addresses (bookmarks, links in the log).
      { path: "/kobo", element: <Navigate to="/settings/kobo" replace /> },
      { path: "/sync", element: <Navigate to="/settings/hardcover" replace /> },
      { path: "/jobs", element: <MoveTo path="/settings/jobs" /> },
      { path: "/activity", element: <MoveTo path="/settings/activity" /> },
      { path: "/log", element: <MoveTo path="/settings/activity" /> },
      { path: "*", element: <NotFoundPage /> },
    ],
  },
]);

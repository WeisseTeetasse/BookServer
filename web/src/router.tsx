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
import { LogPage } from "./activity/LogPage";

export const router = createBrowserRouter([
  {
    element: <Shell />,
    children: [
      { path: "/", element: <HomePage /> },
      { path: "/library", element: <LibraryPage tab="books" /> },
      { path: "/library/authors", element: <LibraryPage tab="authors" /> },
      { path: "/library/series", element: <LibraryPage tab="series" /> },
      { path: "/books/:bookId", element: <BookPage /> },
      { path: "/authors/:authorId", element: <AuthorPage /> },
      { path: "/series/:seriesId", element: <SeriesPage /> },
      { path: "/jobs", element: <JobsPage /> },
      { path: "/log", element: <LogPage /> },
      { path: "/review", element: <ReviewPage /> },
      { path: "/kobo", element: <KoboPage /> },
      { path: "/settings/hardcover", element: <HardcoverSyncPage /> },
      { path: "*", element: <NotFoundPage /> },
    ],
  },
]);

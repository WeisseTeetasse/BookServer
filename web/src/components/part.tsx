// Parts of the app that load when they are first opened. Their file names
// change with every build, so a window left open over an update of the server
// asks for one that is gone.
import { useRouteError } from "react-router";
import { LoadFailed } from "../library/parts";

/**
 * Loads a part for the page at `path`. When it is gone, the page is opened
 * anew with the server's current app. Not when this window was just loaded
 * there, which would go round in circles, nor while the server is away.
 */
export async function loadPart<T>(load: () => Promise<T>, path: string, open: (path: string) => void = (p) => window.location.assign(p)): Promise<T> {
  try {
    return await load();
  } catch (err) {
    if (window.location.pathname === path) throw err;
    const app = await fetch(path, { cache: "no-store" }).catch(() => null);
    if (!app?.ok) throw err;
    open(path);
    return new Promise<T>(() => {}); // the window is leaving
  }
}

/** In place of a page whose part did not load. */
export function PartFailed({ what }: { what: string }) {
  return <LoadFailed what={what} error={useRouteError()} retry={() => window.location.reload()} />;
}

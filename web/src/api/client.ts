// The only place that knows where the server is. Everything else talks to
// the API through `api` (typed from api/openapi.yaml) and the event stream.
import createClient from "openapi-fetch";
import type { components, paths } from "./schema";

/** Server origin. Empty = same origin (UI served by the server or the dev proxy). */
export const API_ORIGIN: string = import.meta.env.VITE_API_ORIGIN ?? "";

export const api = createClient<paths>({ baseUrl: `${API_ORIGIN}/api` });

export type Job = components["schemas"]["Job"];
export type JobStatus = components["schemas"]["JobStatus"];
export type JobTask = components["schemas"]["JobTask"];
export type Book = components["schemas"]["Book"];
export type BookSummary = components["schemas"]["BookSummary"];
export type BookPage = components["schemas"]["BookPage"];
export type Health = components["schemas"]["Health"];
export type Pref = components["schemas"]["Pref"];
export type ReadingStatus = components["schemas"]["ReadingStatus"];
export type JobEvent = components["schemas"]["JobEvent"];
export type LibraryEvent = components["schemas"]["LibraryEvent"];
export type PrefsEvent = components["schemas"]["PrefsEvent"];
export type HelloEvent = components["schemas"]["HelloEvent"];
export type HighlightsEvent = components["schemas"]["HighlightsEvent"];
export type HardcoverEvent = components["schemas"]["HardcoverEvent"];
export type PlaceEvent = components["schemas"]["PlaceEvent"];

/** The server answered, but with an error. No answer at all is fetch's own TypeError. */
export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
  }
}

/** Turns an openapi-fetch result into data or a thrown Error (for TanStack Query). */
export function unwrap<T>(res: { data?: T; error?: unknown; response: Response }): T {
  if (res.error !== undefined || res.data === undefined) {
    const msg =
      (res.error as { error?: string } | undefined)?.error ?? `${res.response.status} ${res.response.statusText}`;
    throw new ApiError(msg, res.response.status);
  }
  return res.data;
}

export function absoluteUrl(path: string): string {
  return path.startsWith("/") ? API_ORIGIN + path : path;
}

import type { ReadingStatus } from "./client";

/** What the UI calls each reading status, everywhere (a read book is "Read"). */
export const STATUS_LABEL: Record<ReadingStatus, string> = {
  want: "Want to read",
  reading: "Reading",
  read: "Read",
  dnf: "DNF",
};

// Words and dates for the Stats pages. Days are YYYY-MM-DD in the server's
// time zone; they are never turned into the browser's.
export const DAY = 86_400_000;
export const MONTHS = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];
export const WEEKDAYS = ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"];

const utc = (day: string) => Date.parse(`${day}T00:00:00Z`);
export const addDays = (day: string, n: number) => new Date(utc(day) + n * DAY).toISOString().slice(0, 10);
export const daysBetween = (a: string, b: string) => Math.round((utc(b) - utc(a)) / DAY);
/** 0 is Monday. */
export const weekday = (day: string) => (new Date(utc(day)).getUTCDay() + 6) % 7;
export const dayOf = (day: string) => Number(day.slice(8, 10));
export const monthOf = (day: string) => Number(day.slice(5, 7));
export const yearOf = (day: string) => Number(day.slice(0, 4));
export const monthName = (day: string) => MONTHS[monthOf(day) - 1];
export const short = (month: string) => month.slice(0, 3);
export const dayText = (day: string) => `${dayOf(day)} ${monthName(day)}`;
export const addMonths = (month: string, n: number) => {
  const i = yearOf(month) * 12 + monthOf(month) - 1 + n;
  return `${String(Math.floor(i / 12)).padStart(4, "0")}-${String((i % 12) + 1).padStart(2, "0")}`;
};

export const num = (n: number) => n.toLocaleString("en-US");
export const count = (n: number, one: string) => `${num(n)} ${one}${n === 1 ? "" : "s"}`;
export const minutes = (m: number) => (m < 60 ? `${m} min` : `${Math.floor(m / 60)} h${m % 60 ? ` ${m % 60} min` : ""}`);
/** Reading time as one round figure. */
export const hours = (m: number) => (m < 60 ? `${m} min` : `${num(Math.round(m / 60))} h`);
/** The title without its subtitle ("… Book Two of The Captive's War" is one too). */
export const title = (t: string) => t.split(": ")[0].replace(/,? Book (\d+|One|Two|Three|Four|Five|Six|Seven|Eight|Nine|Ten) (of|in) .*$/, "").trim() || t;
const WORDS = ["No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"];
/** A number that starts a sentence. */
export const word = (n: number) => WORDS[n] ?? num(n);
export const percent = (share: number) => `${Math.round(share * 100)}%`;
export const authorNames = (a: string[]) => a.join(", ");

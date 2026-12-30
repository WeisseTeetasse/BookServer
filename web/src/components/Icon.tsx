// Small line-icon set (24×24, stroke = currentColor). Add a name here to use it anywhere.
const P = {
  home: <path d="M3 11l9-8 9 8v9a1 1 0 0 1-1 1h-5v-6h-6v6H4a1 1 0 0 1-1-1z" />,
  books: (
    <>
      <rect x="3" y="3" width="5" height="18" rx="1.5" />
      <rect x="10" y="3" width="5" height="18" rx="1.5" />
      <path d="M18 5l3 15" />
    </>
  ),
  plus: <path d="M12 5v14M5 12h14" />,
  ereader: (
    <>
      <rect x="5" y="2.5" width="14" height="19" rx="2.5" />
      <path d="M9 7h6M9 10.5h6M9 14h4" />
    </>
  ),
  x: <path d="M6 6l12 12M18 6L6 18" />,
  check: <path d="M5 12.5l4.5 4.5L19 7.5" />,
  right: <path d="M9 5l7 7-7 7" />,
  arrow: <path d="M4 12h16M14 6l6 6-6 6" />,
  open: (
    <>
      <path d="M12 6.5C10 5 7 4.5 3 5v13c4-.5 7 0 9 1.5 2-1.5 5-2 9-1.5V5c-4-.5-7 0-9 1.5z" />
      <path d="M12 6.5v13" />
    </>
  ),
  trash: <path d="M4 7h16M9 7V4.5h6V7M6.5 7l1 13h9l1-13" />,
  layers: (
    <>
      <path d="M12 3l9 5-9 5-9-5z" />
      <path d="M3 13l9 5 9-5" />
    </>
  ),
  grip: (
    <>
      {[6, 12, 18].map((y) => (
        <g key={y} fill="currentColor" stroke="none">
          <circle cx="9" cy={y} r="1.4" />
          <circle cx="15" cy={y} r="1.4" />
        </g>
      ))}
    </>
  ),
  gear: (
    <>
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.9 2.9l-.1-.1a1.7 1.7 0 0 0-2.8 1.2V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-2.8-1.2l-.1.1a2 2 0 1 1-2.9-2.9l.1-.1a1.7 1.7 0 0 0-1.2-2.8H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.2-2.8l-.1-.1a2 2 0 1 1 2.9-2.9l.1.1a1.7 1.7 0 0 0 2.8-1.2V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 2.8 1.2l.1-.1a2 2 0 1 1 2.9 2.9l-.1.1a1.7 1.7 0 0 0 1.2 2.8h.1a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z" />
    </>
  ),
  layout: (
    <>
      <rect x="3" y="3.5" width="18" height="17" rx="2.5" />
      <path d="M3 9.5h18M9.5 9.5v11" />
    </>
  ),
  resize: <path d="M20 12v8h-8M20 20L9 9" />,
  chart: <path d="M4 20V10M10 20V4M16 20v-7M21 20H3" />,
  bolt: <path d="M13 3L5 13.5h6L10 21l8-10.5h-6z" />,
  sparkle: <path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8zM19 15l.8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8z" />,
  shelf: (
    <>
      <path d="M3 20h18" />
      <rect x="4.5" y="6" width="4" height="14" rx="1" />
      <rect x="10" y="3.5" width="4" height="16.5" rx="1" />
      <path d="M16 8.5l3.6-1 3 12" />
    </>
  ),
  // home widgets (feat/widget-home)
  upload: <path d="M12 16V4M7 9l5-5 5 5M4 15v4a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-4" />,
  list: <path d="M9 6h11M9 12h11M9 18h11M4.5 6h.01M4.5 12h.01M4.5 18h.01" />,
  server: <path d="M4 4.5h16v6H4zM4 13.5h16v6H4zM8 7.5h.01M8 16.5h.01" />,
  shuffle: <path d="M16 4h4v4M4 20L20 4M20 16v4h-4M15 15l5 5M4 4l5 5" />,
  calendar: (
    <>
      <rect x="3.5" y="5" width="17" height="15.5" rx="2" />
      <path d="M3.5 10h17M8 3v4M16 3v4" />
    </>
  ),
  grid: (
    <>
      <rect x="4" y="4" width="7" height="7" rx="1.5" />
      <rect x="13" y="4" width="7" height="7" rx="1.5" />
      <rect x="4" y="13" width="7" height="7" rx="1.5" />
      <rect x="13" y="13" width="7" height="7" rx="1.5" />
    </>
  ),
  target: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <circle cx="12" cy="12" r="4.5" />
      <circle cx="12" cy="12" r=".8" />
    </>
  ),
  flame: <path d="M12 21c-3.9 0-6.5-2.6-6.5-6.2 0-3.4 2.4-5.4 3.6-8.3.6 1.6 1.6 2.6 2.6 3 0-2.6 1.2-5 3.3-6.5-.2 3 3.5 5.6 3.5 10.3 0 4.1-2.6 7.7-6.5 7.7z" />,
  search: (
    <>
      <circle cx="11" cy="11" r="6.5" />
      <path d="M16 16l4.5 4.5" />
    </>
  ),
  // A highlighter pen over a marked line. (The old pair of quote marks read
  // as "SS" runes at small sizes and must not come back.)
  highlighter: (
    <>
      <path d="M15 3.5l5.5 5.5-8 8-5.5-5.5z" />
      <path d="M7 11.5l-1.5 4.5 2.5 2.5 4.5-1.5" />
      <path d="M5.5 16l-2 2 1.5 1.5" />
      <path d="M14 20.5h7" />
    </>
  ),
  star: <path d="M12 3.6l2.6 5.3 5.8.8-4.2 4.1 1 5.8L12 16.9l-5.2 2.7 1-5.8-4.2-4.1 5.8-.8z" />,
  external: <path d="M14 4h6v6M20 4l-9 9M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5" />,
} as const;

export type IconName = keyof typeof P;

export function Icon({ name, size = 18, stroke = 1.9, className }: { name: IconName; size?: number; stroke?: number; className?: string }) {
  return (
    <svg
      className={`ic ${className ?? ""}`}
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={stroke}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {P[name]}
    </svg>
  );
}

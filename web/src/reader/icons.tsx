// The line icons of the reader, as in the mockup (24×24, stroke = currentColor).
const P = {
  list: <path d="M9 6h11M9 12h11M9 18h11M4.5 6h.01M4.5 12h.01M4.5 18h.01" />,
  search: (
    <>
      <circle cx="11" cy="11" r="6.5" />
      <path d="M16 16l4.5 4.5" />
    </>
  ),
  pen: <path d="M9 14.5l-3.5 3.5H3.5l2.6-6.1 8.5-8.4 5.9 5.9-8.5 8.5L9 14.5M6.5 11.5l6 6M13 21h8" />,
  x: <path d="M6 6l12 12M18 6L6 18" />,
  expand: <path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" />,
  shrink: <path d="M9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5" />,
  note: <path d="M5 4h14v11l-5 5H5zM14 20v-5h5M8.5 9h7M8.5 12.5h4" />,
  ereader: (
    <>
      <rect x="5" y="2.5" width="14" height="19" rx="2.5" />
      <path d="M9 7h6M9 10.5h6M9 14h4" />
    </>
  ),
  web: (
    <>
      <rect x="3" y="4" width="18" height="13" rx="2" />
      <path d="M8 21h8M12 17v4" />
    </>
  ),
  copy: (
    <>
      <rect x="8" y="8" width="12" height="12" rx="2" />
      <path d="M16 8V5a1 1 0 0 0-1-1H5a1 1 0 0 0-1 1v10a1 1 0 0 0 1 1h3" />
    </>
  ),
};

export function ReaderIcon({ name }: { name: keyof typeof P }) {
  return (
    <svg className="reader-i" viewBox="0 0 24 24" aria-hidden="true">
      {P[name]}
    </svg>
  );
}

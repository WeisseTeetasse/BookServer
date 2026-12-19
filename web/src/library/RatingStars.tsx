// Stars in half steps: the owner's rating on the book page and in the review
// queue. Styles (.bp-star*) are in bookpage.css.
import { useState } from "react";
import "./bookpage.css";

export const Star = () => (
  <svg viewBox="0 0 24 24" aria-hidden>
    <path d="M12 2.8l2.85 5.8 6.4.93-4.63 4.5 1.1 6.37L12 17.4l-5.72 3 1.1-6.37-4.63-4.5 6.4-.93z" />
  </svg>
);

/** Big stars to click, half steps; clicking the current rating clears it (0). */
export function RatingStars({ value, onRate }: { value: number; onRate: (rating: number) => void }) {
  const [hover, setHover] = useState<number | null>(null);
  const shown = hover ?? value;
  return (
    <span className="bp-stars" onMouseLeave={() => setHover(null)} role="group" aria-label="Rating">
      {[1, 2, 3, 4, 5].map((n) => {
        const fill = Math.max(0, Math.min(1, shown - (n - 1)));
        return (
          <span key={n} className="bp-star">
            <Star />
            <span className="bp-star-fill" style={{ width: `${fill * 100}%` }}>
              <Star />
            </span>
            {[n - 0.5, n].map((r) => (
              <button
                key={r}
                type="button"
                className={r % 1 ? "half l" : "half r"}
                aria-label={`${r} stars`}
                aria-pressed={r === value}
                onMouseEnter={() => setHover(r)}
                onFocus={() => setHover(r)}
                onBlur={() => setHover(null)}
                onClick={() => onRate(r === value ? 0 : r)}
              />
            ))}
          </span>
        );
      })}
    </span>
  );
}

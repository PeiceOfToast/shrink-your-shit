import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { Series } from "../api/types.ts";
import type { DayTip } from "../format/dayTip.ts";

// The draft's 30-day stacked bars (dashboard.html draw()): same geometry, measured from the container width.
const DAYS = 30;
const H = 64;
const TOP = 6;
const BASE = H - 6;

// tip(i) gives the tooltip for day i. The chart is one tab stop: the arrow keys (Home, End) move day by day, a mouse
// hovers, and a touch taps. A tap or click elsewhere, Escape, or leaving the chart hides the tooltip.
export function Bars({ series, tip, label }: { series: Series[]; tip: (i: number) => DayTip; label: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const tipRef = useRef<HTMLDivElement>(null);
  const tipId = useId();
  const [W, setW] = useState(600);
  const [active, setActive] = useState<number | null>(null);

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => setW(el.clientWidth || 600);
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  useEffect(() => {
    if (active == null) return;
    const outside = (e: PointerEvent) => {
      if (!ref.current?.contains(e.target as Node)) setActive(null);
    };
    document.addEventListener("pointerdown", outside);
    return () => document.removeEventListener("pointerdown", outside);
  }, [active]);

  // Centred on its day, pulled in at either edge so it stays inside the chart's box (and so the card's).
  useLayoutEffect(() => {
    const t = tipRef.current;
    if (active == null || !t) return;
    const centre = (active + 0.5) * (W / DAYS);
    const left = Math.min(Math.max(centre - t.offsetWidth / 2, 0), W - t.offsetWidth);
    t.style.left = `${Math.max(0, left)}px`;
  }, [active, W]);

  const dayAt = (clientX: number) => {
    const el = ref.current;
    if (!el) return 0;
    const r = el.getBoundingClientRect();
    return Math.min(Math.max(Math.floor(((clientX - r.left) / r.width) * DAYS), 0), DAYS - 1);
  };

  const bw = W / DAYS;
  const barW = Math.min(14, bw * 0.7);
  const sums = Array.from({ length: DAYS }, (_, i) => series.reduce((a, s) => a + (s.v[i] ?? 0), 0));
  const max = Math.max(...sums, 1);
  const rects: ReactNode[] = [];

  for (let i = 0; i < DAYS; i++) {
    const x = i * bw + (bw - barW) / 2;
    if (series[0].v[i] == null) {
      rects.push(<rect key={`${i}-empty`} x={x} y={BASE - 2} width={barW} height={2} fill="var(--border)" />);
      continue;
    }
    const first = series[0].v[i] ?? 0;
    if (first < 0) continue; // a day that went down draws no bar; its tooltip says so
    let y = BASE;
    series.forEach((s, k) => {
      const h = ((BASE - TOP) * (s.v[i] ?? 0)) / max;
      if (h <= 0) return;
      y -= h;
      rects.push(
        <rect
          key={`${i}-${k}`}
          x={x}
          y={y}
          width={barW}
          height={Math.max(1, h - (k ? 1 : 0))}
          rx={k === series.length - 1 ? 2 : 0}
          fill={`var(--${s.c})`}
        />,
      );
    });
  }

  const shown = active == null ? null : tip(active);

  return (
    <div
      className="bars"
      ref={ref}
      tabIndex={0}
      role="group"
      aria-label={label}
      aria-describedby={shown ? tipId : undefined}
      onPointerDown={(e) => setActive(dayAt(e.clientX))}
      onPointerMove={(e) => {
        if (e.pointerType === "mouse") setActive(dayAt(e.clientX));
      }}
      onPointerLeave={(e) => {
        if (e.pointerType === "mouse") setActive(null);
      }}
      onFocus={() => setActive((a) => a ?? DAYS - 1)}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setActive(null);
      }}
      onKeyDown={(e) => {
        const cur = active ?? DAYS - 1;
        let next: number | null = null;
        if (e.key === "ArrowLeft") next = Math.max(cur - 1, 0);
        else if (e.key === "ArrowRight") next = Math.min(cur + 1, DAYS - 1);
        else if (e.key === "Home") next = 0;
        else if (e.key === "End") next = DAYS - 1;
        else if (e.key === "Escape") {
          setActive(null);
          return;
        }
        if (next == null) return;
        e.preventDefault();
        setActive(next);
      }}
    >
      <svg viewBox={`0 0 ${W} ${H}`} role="img" aria-label="last 30 days">
        <line x1={0} x2={W} y1={BASE} y2={BASE} stroke="var(--strong)" />
        {rects}
      </svg>
      {shown && (
        <div id={tipId} role="tooltip" className="bars-tip" ref={tipRef}>
          <b>{shown.title}</b>
          {shown.rows.map((r, k) => (
            <span key={k} className="bars-tip-row">
              {r.color && <i aria-hidden="true" style={{ background: `var(--${r.color})` }} />}
              {r.text}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

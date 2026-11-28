// The converting pace per GB: the overview gives seconds per GB (0 when the seven-day window has no bytes, so there is
// nothing to say). Seconds are rounded once, then split into minutes and seconds.
function totalSeconds(secPerGB: number): number {
  return Math.round(secPerGB);
}

// "2:10", the tile's pace.
export function paceLabel(secPerGB: number): string {
  const t = totalSeconds(secPerGB);
  return `${Math.floor(t / 60)}:${String(t % 60).padStart(2, "0")}`;
}

// The same pace in words, for the sentence under the tiles: "2 min 10 s".
export function paceWords(secPerGB: number): string {
  const t = totalSeconds(secPerGB);
  return `${Math.floor(t / 60)} min ${t % 60} s`;
}

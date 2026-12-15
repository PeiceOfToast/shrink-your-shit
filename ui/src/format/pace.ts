// The converting pace per GB: the overview gives seconds per GB (0 when the seven-day window has no bytes, so there is
// nothing to say). Seconds are rounded once, then split, so the seconds never read 60 (review-975).
// In words, for the tile and the sentence under the tiles alike: "42 s", "2 min 10 s", and from an hour "13 h 18 min"
// (seconds dropped). A clock form like "798:01" read as a time of day (sweep-6014d0d P2-2).
export function paceWords(secPerGB: number): string {
  const t = Math.round(secPerGB);
  const h = Math.floor(t / 3600);
  const m = Math.floor((t % 3600) / 60);
  const s = t % 60;
  if (h > 0) return `${h} h ${m} min`;
  if (m > 0) return `${m} min ${s} s`;
  return `${s} s`;
}

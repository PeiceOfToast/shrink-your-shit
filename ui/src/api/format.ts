export function formatCount(n: number): string {
  return n.toLocaleString("en-US");
}

export function formatGB(n: number): string {
  return `${n.toFixed(1)} GB`;
}

export function formatBytes(bytes: number): string {
  const gb = bytes / 1e9;
  return gb >= 100 ? `${Math.round(gb)} GB` : `${gb.toFixed(0)} GB`;
}

// A whole percent with a no-break space before the %, so the % never wraps onto its own line.
export function formatPct(n: number): string {
  return `${Math.round(n)} %`;
}

export function formatCount(n: number): string {
  return n.toLocaleString("en-US");
}

export function formatGB(n: number): string {
  return `${n.toFixed(1)} GB`;
}

// A total that can be negative (a replaced-bigger file takes away from the saving): a negative one reads as an increase.
export function formatSignedGB(bytes: number): string {
  const gb = bytes / 1e9;
  return gb < 0 ? `${formatGB(-gb)} bigger` : formatGB(gb);
}

export function formatBytes(bytes: number): string {
  const gb = bytes / 1e9;
  return gb >= 100 ? `${Math.round(gb)} GB` : `${gb.toFixed(0)} GB`;
}

// A whole percent with a no-break space before the %, so the % never wraps onto its own line.
export function formatPct(n: number): string {
  // A negative saving reads as an increase, never as a minus sign.
  if (n < 0) return `${Math.round(-n)}\u00A0% bigger`;
  return `${Math.round(n)} %`;
}

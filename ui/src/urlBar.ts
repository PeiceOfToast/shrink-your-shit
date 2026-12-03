// Puts a URL in the address bar without a move: the page stays as it is (no popstate, no re-render from the router), and a
// reload opens that URL. Plain module, so the node tests can load it without the router's JSX.
export function replaceUrl(to: string): void {
  if (to !== location.pathname + location.search) history.replaceState(null, "", to);
}

// The address an old guided page address moves to: a new workflow's editor, or a saved workflow's own page. Null for any
// other path. The caller keeps the search (the starter), so /workflows/new/guided?starter=X becomes /workflows/new/editor?starter=X.
export function guidedTarget(pathname: string): string | null {
  const parts = pathname.split("/").filter(Boolean).map(decodeURIComponent);
  if (parts.length !== 3 || parts[0] !== "workflows" || parts[2] !== "guided") return null;
  return parts[1] === "new" ? "/workflows/new/editor" : `/workflows/${encodeURIComponent(parts[1])}`;
}

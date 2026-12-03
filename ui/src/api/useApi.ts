import { useEffect, useState } from "react";
import { onForcedStateChange } from "./mock.ts";
import { connectionAfterError, setConnection } from "./connection.ts";
import { ApiError } from "./errors.ts";
import { onRefresh, viewsFromKey } from "./refresh.ts";

export interface ApiState<T> {
  data?: T;
  error?: string;
  // The ApiError code, so a page can tell "not found" from a load failure.
  code?: string;
  loading: boolean;
  reload: () => void;
}

// Runs one API call and refetches when the dev state switcher changes the mock state. views names what the page shows
// (see viewsFor in events.ts): a live frame for one of them refetches it; no views means every frame refetches it.
// options.resync: false keeps a load that must not run again on its own (a POST that mints something) out of a resync.
export function useApi<T>(load: () => Promise<T>, deps: unknown[] = [], views?: readonly string[], options: { resync?: boolean } = {}): ApiState<T> {
  const [state, setState] = useState<{ data?: T; error?: string; code?: string; loading: boolean }>({ loading: true });
  const [tick, setTick] = useState(0);

  useEffect(() => onForcedStateChange(() => setTick((t) => t + 1)), []);
  // A live event or a resync asks the mounted loads that show it to run again.
  const viewKey = views ? views.join("|") : undefined;
  const resync = options.resync !== false;
  useEffect(() => onRefresh(() => setTick((t) => t + 1), viewsFromKey(viewKey), resync), [viewKey, resync]);

  useEffect(() => {
    let alive = true;
    setState((s) => ({ data: s.data, loading: true }));
    load().then(
      (data) => {
        if (!alive) return;
        // No connection change here: a load can resolve from sample data without a server call, and http.ts
        // already records whether the server answered.
        setState({ data, loading: false });
      },
      (e: unknown) => {
        if (!alive) return;
        const conn = connectionAfterError(e);
        if (conn !== null) setConnection(conn);
        setState({ loading: false, error: e instanceof Error ? e.message : String(e), code: e instanceof ApiError ? e.code : undefined });
      },
    );
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tick, ...deps]);

  return { ...state, reload: () => setTick((t) => t + 1) };
}

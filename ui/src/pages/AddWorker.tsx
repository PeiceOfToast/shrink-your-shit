import { useEffect, useState } from "react";
import { navigate } from "../router.tsx";
import { api, ApiError, type JoinRequest, type Worker } from "../api/index.ts";
import { useApi } from "../api/useApi.ts";
import { useKeys } from "../ui/useKeys.ts";
import { clock } from "../format/time.ts";
import { errorText } from "./workerParts.tsx";
import { SEND_FILES_LINE, libraryPageHref } from "../format/noLibrary.ts";

// Add worker (page 10): shows the command to run on the other machine, then waits for its join request.
// A join request is answered with Allow or Deny; the worker appears only after Allow.
export function AddWorker({ onClose }: { onClose: () => void }) {
  // Minted on open and by "Make a new code" (newCode). Neither a frame nor a resync re-runs it: a reload would mint a new
  // code and drop the wait on the old one.
  const pair = useApi(() => api.createPairing(), [], [], { resync: false });
  const [request, setRequest] = useState<JoinRequest | null>(null);
  const [joined, setJoined] = useState<Worker | null>(null);
  const [denied, setDenied] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [expired, setExpired] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const pairId = pair.data?.id;
  const command = pair.data?.command;

  const copy = () => {
    if (!command) return;
    const cantCopy = () => setErr("Can't copy here. Select the command and copy it.");
    // The clipboard API is missing on plain HTTP, so say so rather than fail silently.
    if (!navigator.clipboard) return cantCopy();
    navigator.clipboard.writeText(command).then(() => setCopied(true), cantCopy);
  };

  // The wait is one long request that answers when the other machine asks, or 410 when the code ran out. An expired
  // code shows the server's sentence and a button for a new code. A server answer that is not an expiry stops the wait
  // and shows its sentence. Only a dropped connection (unreachable) is waited on again, after 3 s.
  useEffect(() => {
    if (!pairId) return;
    let alive = true;
    let again: ReturnType<typeof setTimeout> | undefined;
    const wait = () => {
      api.waitForJoinRequest(pairId).then(
        (r) => alive && setRequest(r),
        (e: unknown) => {
          if (!alive) return;
          if (e instanceof ApiError && e.code === "pairing_expired") {
            setExpired(e.message);
            return;
          }
          if (!(e instanceof ApiError && e.code === "unreachable")) {
            setErr(errorText(e));
            return;
          }
          again = setTimeout(wait, 3000);
        },
      );
    };
    wait();
    return () => {
      alive = false;
      clearTimeout(again);
    };
  }, [pairId]);

  const newCode = () => {
    setExpired(null);
    setRequest(null);
    pair.reload();
  };

  const decide = (allow: boolean) => {
    if (!request) return;
    setBusy(true);
    setErr(null);
    const done = allow ? api.allowJoinRequest(request.id).then(setJoined) : api.denyJoinRequest(request.id).then(() => setDenied(true));
    done.catch((e: unknown) => setErr(errorText(e))).finally(() => setBusy(false));
  };

  useKeys((e) => {
    if (e.key === "Escape") onClose();
  });

  return (
    <>
      <div className="scrim" onClick={onClose} />
      <aside className="ov panel" role="dialog" aria-modal="true" aria-labelledby="add-worker-title">
        <div className="ovh">
          <div style={{ minWidth: 0 }}>
            <h2 id="add-worker-title">Add worker</h2>
            <div className="muted xs">Another computer or NAS that converts files for this server.</div>
          </div>
          <span className="sp"></span>
          <button type="button" className="btn ghost sm" onClick={onClose} aria-label="Close">Close</button>
        </div>

        <div className="ovb">
          {pair.error && !pair.data && (pair.code === "not_yet" ? (
            // The server has no route for adding a worker yet: say so, and offer no retry that cannot succeed.
            <p className="bad">{pair.error}</p>
          ) : (
            <p className="bad">Can't create the command. <button type="button" className="btn ghost sm" onClick={pair.reload}>Try now</button></p>
          ))}
          {pair.loading && !pair.data && <span className="skel" style={{ height: 80 }} />}
          {expired && (
            <p className="bad">{expired} <button type="button" className="btn sm" onClick={newCode}>Make a new code</button></p>
          )}
          {pair.data && (
            <>
              <p>Run this on the other machine:</p>
              <pre className="cmd">{pair.data.command}</pre>
              <div className="row">
                <button type="button" className="btn sm" onClick={copy}>{copied ? "Copied" : "Copy command"}</button>
              </div>
              <p className="muted sm">The code works until {clock(pair.data.expiresAt)}.</p>
              {!joined && !denied && !request && <p className="muted">Waiting for the other machine to ask to join…</p>}
              {pair.data.plainHTTP && (
                <div className="note">
                  <span>This server is reached over plain HTTP, so the code travels unencrypted. Only join on a network you trust.</span>
                </div>
              )}

              {joined && (
                <div className="note">
                  <span>
                    <b>{joined.name} joined.</b>{" "}
                    {joined.local ? null : (
                      <>
                        Choose which libraries it can work on.
                        <br />
                        <span className="muted sm">{SEND_FILES_LINE}</span>
                      </>
                    )}
                  </span>
                </div>
              )}
              {denied && <p className="muted">Denied.</p>}
              {!joined && !denied && request && (
                <div className="note">
                  <span>
                    <b>{request.name}</b> ({request.address}) asks to join.{" "}
                    <button type="button" className="btn primary sm" onClick={() => decide(true)} disabled={busy}>Allow</button>{" "}
                    <button type="button" className="btn ghost sm" onClick={() => decide(false)} disabled={busy}>Deny</button>
                  </span>
                </div>
              )}
              {err && <p className="err" role="alert">{err}</p>}
            </>
          )}
        </div>

        <div className="ovf">
          <span className="sp"></span>
          {joined && (
            <button type="button" className="btn primary sm" onClick={() => navigate(joined.local ? `/workers/${joined.id}` : libraryPageHref(joined.id))}>
              {joined.local ? "Open its page" : "Choose libraries"}
            </button>
          )}
        </div>
      </aside>
    </>
  );
}

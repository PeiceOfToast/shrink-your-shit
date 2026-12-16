import { useDialogFocus } from "../ui/useDialogFocus.ts";
import { useState } from "react";
import { api } from "../api/index.ts";
import { useApi } from "../api/useApi.ts";
import { useKeys } from "../ui/useKeys.ts";

// Add worker (page 10): the one line to run on the new machine. There is no code and no wait here: the machine's request
// shows under Waiting to join on the Workers page, where it is allowed or denied.
export function AddWorker({ onClose }: { onClose: () => void }) {
  const dlg = useDialogFocus<HTMLElement>(true);
  const join = useApi(() => api.getJoinCommand(), [], []);
  // Which line was copied last, so only that line's button says "Copied".
  const [copied, setCopied] = useState<"wget" | "curl" | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const command = join.data?.command;
  const curlCommand = join.data?.curlCommand;

  const copy = (which: "wget" | "curl", line: string | undefined) => {
    if (!line) return;
    setErr(null); // a new try clears an old error
    // A failed copy clears "Copied" too, so the card never says both.
    const cantCopy = () => { setCopied(null); setErr("Can't copy here. Select the command and copy it."); };
    // The clipboard API is missing on plain HTTP, so say so rather than fail silently.
    if (!navigator.clipboard) return cantCopy();
    navigator.clipboard.writeText(line).then(() => setCopied(which), cantCopy);
  };

  useKeys((e) => {
    if (e.key === "Escape") onClose();
  });

  return (
    <>
      <div className="scrim" onClick={onClose} />
      <aside className="ov panel" ref={dlg} role="dialog" aria-modal="true" aria-labelledby="add-worker-title">
        <div className="ovh">
          <div style={{ minWidth: 0 }}>
            <h2 id="add-worker-title">Add worker</h2>
            <div className="muted xs">Another computer or NAS that converts files for this server.</div>
          </div>
          <span className="sp"></span>
          <button type="button" className="btn ghost sm" onClick={onClose} aria-label="Close">Close</button>
        </div>

        <div className="ovb">
          {join.error && !join.data && (join.code === "not_yet" ? (
            // The server has no route for the command yet: say so, and offer no retry that cannot succeed.
            <p className="bad">{join.error}</p>
          ) : (
            <p className="bad">Can't create the command. <button type="button" className="btn ghost sm" onClick={join.reload}>Try now</button></p>
          ))}
          {join.loading && !join.data && <span className="skel" style={{ height: 80 }} />}
          {join.data && !join.data.command && (
            // The server gives no line when its -listen address isn't a plain host:port (#1111). The line comes from -listen,
            // not from the address in the browser, and only an explicit IPv6 one gets here; the installer's 0.0.0.0 never does.
            // .note is a flex row (icon + text): the sentence sits in one span, or its text and <code> split into columns.
            <p className="note" role="status">
              <span>
                This server listens on an IPv6 address, which can't go in a worker's command. Workers join over IPv4: start
                the server with <code>-listen 0.0.0.0:8484</code> (the installer's setting), then Add worker again.
              </span>
            </p>
          )}
          {join.data?.command && (
            <>
              <p>Run this on the new machine. It installs syp and asks to join this server.</p>
              <pre className="cmd">{join.data.command}</pre>
              <div className="row">
                <button type="button" className="btn sm" onClick={() => copy("wget", command)}>{copied === "wget" ? "Copied" : "Copy command"}</button>
              </div>
              {/* wget leads: stock Debian and Ubuntu containers have wget but no curl. */}
              {curlCommand && (
                <>
                  <p className="muted">Prefer curl?</p>
                  <pre className="cmd">{curlCommand}</pre>
                  <div className="row">
                    <button type="button" className="btn sm" onClick={() => copy("curl", curlCommand)}>{copied === "curl" ? "Copied" : "Copy curl command"}</button>
                  </div>
                </>
              )}
              {/* A fresh container often has no sudo and runs as root already, so the line works without it. */}
              <p className="muted">Already root (a fresh Debian container has no sudo)? Drop <code>sudo</code> from the line.</p>
              <p className="muted">
                Its request will show under <b>Waiting to join</b> on this page. Allow it there to add the worker.
              </p>
              {join.data.plainHTTP && (
                <div className="note">
                  <span>This server is reached over plain HTTP, so the request travels unencrypted. Only join on a network you trust.</span>
                </div>
              )}
              {err && <p className="err" role="alert">{err}</p>}
            </>
          )}
        </div>
      </aside>
    </>
  );
}

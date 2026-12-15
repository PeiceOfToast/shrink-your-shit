import { useEffect, useId, useState } from "react";
import { api, ApiError } from "../api/index.ts";
import type { ShareType } from "../api/types.ts";

// Share address help: the forms the server accepts, where to find the path on a NAS, and what the app read as the
// person types. The server reads the address (GET /shares/address); the page never parses it itself.

export const READ_AS_DELAY_MS = 300;

type Read = { kind: "read"; type: ShareType; display: string } | { kind: "refused"; message: string } | null;

// What the address reads as, after a short pause in typing. An empty field reads as nothing. A stale answer is dropped.
export function useShareRead(raw: string): Read {
  const [res, setRes] = useState<Read>(null);
  useEffect(() => {
    const value = raw.trim();
    if (!value) {
      setRes(null);
      return;
    }
    let live = true;
    const timer = setTimeout(() => {
      api.readShareAddress(value).then(
        (a) => {
          if (live) setRes({ kind: "read", type: a.type, display: a.display });
        },
        (e: unknown) => {
          if (!live) return;
          // Only a refused address (invalid_request on raw) gets a hint; anything else shows nothing here.
          const refused = e instanceof ApiError && e.code === "invalid_request" && e.field === "raw";
          setRes(refused ? { kind: "refused", message: e.message } : null);
        },
      );
    }, READ_AS_DELAY_MS);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [raw]);
  return res;
}

// The type comes from the server; the other form is named so a mix-up (an NFS export typed as //server/share) shows before Save.
export const OTHER_FORM: Record<ShareType, string> = {
  smb: "An NFS share? Write it as server:/path instead.",
  nfs: "An SMB (Windows) share? Write it as //server/share instead.",
};

export function ShareAddressRead({ raw }: { raw: string }) {
  const res = useShareRead(raw);
  if (!res) return null;
  return (
    <p className="hint" aria-live="polite">
      {res.kind === "read" ? `Read as ${res.display}. ${OTHER_FORM[res.type]}` : res.message}
    </p>
  );
}

// The toggle is a worded button with aria-expanded, so click, tap and keyboard all open it. Nothing shows on hover.
// Words, not a lone "?": a bare "?" read as a stray character and stretched across the field (review2-1130-fef103b).
export function ShareAddressHelp() {
  const [open, setOpen] = useState(false);
  const panel = useId();
  return (
    <>
      <button type="button" className="btn ghost sm share-help-btn" aria-expanded={open} aria-controls={panel} onClick={() => setOpen((o) => !o)}>
        How to write the address
      </button>
      {open && (
        <div id={panel} className="share-help" role="region" aria-label="How to write a share address">
          <p>Write the address in one of these forms:</p>
          <ul>
            <li>NFS (TrueNAS, Synology, Unraid, Linux): <code>192.168.1.50:/mnt/pool/share</code>, or <code>nfs://192.168.1.50/mnt/pool/share</code></li>
            <li>
              SMB (Windows, TrueNAS and Synology SMB): <code>//192.168.1.50/share</code>, <code>\\192.168.1.50\share</code>, or <code>smb://192.168.1.50/share</code>
            </li>
            <li>A folder inside the share goes at the end: <code>//server/share/sub</code>, <code>server:/export/sub</code></li>
          </ul>
          <p>Where to find the path:</p>
          <ul>
            <li>TrueNAS: Shares, then NFS, shows the full path (<code>/mnt/&lt;pool&gt;/&lt;dataset&gt;</code>). The SMB share name is under Shares, then SMB.</li>
            <li>Synology: Control Panel, Shared Folder, Edit, NFS Permissions shows the mount path (<code>/volume1/&lt;folder&gt;</code>) once an NFS rule is added.</li>
            <li>Unraid: the NFS export is <code>/mnt/user/&lt;share&gt;</code>. The SMB name is the share name.</li>
            <li>Windows: the share name is on the folder's Sharing tab, written as <code>\\PC\share</code>.</li>
          </ul>
        </div>
      )}
    </>
  );
}

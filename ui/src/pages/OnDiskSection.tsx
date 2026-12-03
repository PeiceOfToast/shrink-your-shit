import { useState } from "react";
import { api, type OnDisk } from "../api/index.ts";
import { onDiskMatchText, onDiskSizeText, onDiskVideoText } from "../format/onDisk.ts";
import { ago, dayClock } from "../format/time.ts";

// "On disk now" on a job's page: what is at the job's final path, checked only when the section opens or "Check again"
// is pressed. A job that never replaced a file has no section (the server answers 409 not_replace).
export function OnDiskSection({ jobId, replaced }: { jobId: string; replaced: boolean }) {
  const [open, setOpen] = useState(false);
  const [disk, setDisk] = useState<OnDisk | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [hidden, setHidden] = useState(false);
  if (!replaced || hidden) return null;

  const check = () => {
    setLoading(true);
    setError(null);
    api
      .getOnDisk(jobId)
      .then(setDisk)
      .catch((e: unknown) => {
        if ((e as { code?: unknown })?.code === "not_replace") setHidden(true);
        else setError("Couldn't check the file just now. Try again.");
      })
      .finally(() => setLoading(false));
  };

  // Numbers only for a file that is one of the job's two (result or original); for a changed or missing file the words
  // alone, so no stale size is shown as if it were current.
  const trusted = disk && (disk.matches === "result" || disk.matches === "original");

  return (
    <details
      className="card ondisk"
      open={open}
      onToggle={(e) => {
        const now = e.currentTarget.open;
        setOpen(now);
        if (now && !disk && !loading) check();
      }}
    >
      <summary>On disk now</summary>
      {loading && !disk && <p className="muted sm">Checking…</p>}
      {error && <p className="bad sm" role="alert">{error}</p>}
      {disk && (
        <div className="ondisk-body">
          <p><b>{onDiskMatchText(disk.matches)}</b></p>
          <p className="sm tnum">{disk.path}</p>
          {trusted && (
            <p className="sm tnum">
              {onDiskSizeText(disk)}
              {disk.modifiedAt ? ` · modified ${dayClock(disk.modifiedAt)}` : ""}
              {` · video ${onDiskVideoText(disk)}`}
            </p>
          )}
          <p className="muted sm">Checked {ago(disk.checkedAt)}. Share clients may show a cached listing.</p>
        </div>
      )}
      <button type="button" className="btn ghost sm" onClick={check} disabled={loading}>Check again</button>
    </details>
  );
}

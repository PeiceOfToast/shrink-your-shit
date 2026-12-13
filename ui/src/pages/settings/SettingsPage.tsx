import { useDialogFocus } from "../../ui/useDialogFocus.ts";
import { useKeys } from "../../ui/useKeys.ts";
import { useEffect, useState } from "react";
import { api, isReal, sampleOnly, type Doctor, type SettingsSection } from "../../api/index.ts";
import { SampleBanner } from "../../ui/SampleBanner.tsx";
import { useApi } from "../../api/useApi.ts";
import { Link, navigate } from "../../router.tsx";
import { hasChanges, setAsker } from "../../settings/leaveGuard.ts";
import { Access } from "./Access.tsx";
import { Backup } from "./Backup.tsx";
import { Connections } from "./Connections.tsx";
import { Appearance } from "./Appearance.tsx";
import { General } from "./General.tsx";
import { Trash } from "./Trash.tsx";
import { Health } from "./Health.tsx";
import { Shares } from "./Shares.tsx";
import { Notifications } from "./Notifications.tsx";
import { Processing } from "./Processing.tsx";

const SECTIONS: { key: SettingsSection; label: string }[] = [
  { key: "general", label: "General" },
  { key: "appearance", label: "Appearance" },
  { key: "processing", label: "Processing" },
  { key: "trash", label: "Trash" },
  { key: "connections", label: "Connections" },
  { key: "shares", label: "Network shares" },
  { key: "notifications", label: "Notifications" },
  { key: "backup", label: "Backup" },
  { key: "health", label: "Health check" },
  { key: "access", label: "Access" },
];

function Body({ section, onDoctor }: { section: SettingsSection; onDoctor: (d: Doctor) => void }) {
  switch (section) {
    case "general": return <General />;
    case "appearance": return <Appearance />;
    case "processing": return <Processing />;
    case "trash": return <Trash />;
    // The settings group is real on the real build: Connections and Notifications have their API, so they show their pages.
    // ?api=mock keeps the sample pages.
    case "connections": return isReal("settings") ? <Connections /> : <><SampleBanner /><Connections /></>;
    case "shares": return <><SampleBanner group="libraries" /><Shares /></>;
    case "notifications": return isReal("settings") ? <Notifications /> : <><SampleBanner /><Notifications /></>;
    case "backup": return <Backup />;
    case "health": return <><SampleBanner group="settings" text="these checks are made up. The health check isn't connected yet." /><Health onDoctor={onDoctor} /></>;
    case "access": return <><SampleBanner group="access" /><Access /></>;
  }
}

// Settings (page 11): a section list on the left, the section on the right. On a phone the list is the first screen.
export function SettingsPage({ section }: { section: SettingsSection | null }) {
  const doctor = useApi(() => api.getDoctor(false), [], ["settings:health"]);
  // The Health section reports the answer it shows, so the dot follows an in-page check (Check again, a fix).
  const [freshDoc, setFreshDoc] = useState<Doctor | null>(null);
  // The sample checks include a problem; its red dot would read as real.
  const healthBad = !sampleOnly("settings") && ((freshDoc ?? doctor.data)?.checks.some((c) => c.status === "bad") ?? false);
  const [leave, setLeave] = useState<(() => void) | null>(null);
  const dlg = useDialogFocus<HTMLDivElement>(leave !== null);
  // Escape keeps you on the page (Stay), on the page like the other dialogs (review-1117-506a32b).
  useKeys((e) => { if (e.key === "Escape" && leave) setLeave(null); });

  useEffect(() => {
    setAsker((go) => setLeave(() => go));
    return () => setAsker(null);
  }, []);
  useEffect(() => {
    const warn = (e: BeforeUnloadEvent) => {
      if (hasChanges()) e.preventDefault();
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, []);

  // With no section in the URL, the page shows the first one (desktop). On a phone the CSS hides this body until a section opens
  // (.set:not(.open) .set-main), so the list is still the first screen there.
  const shown = section ?? SECTIONS[0].key;
  const current = SECTIONS.find((s) => s.key === shown);
  return (
    <>
      <div className={`pagehead${section ? " pagehead-desk" : ""}`}>
        <h1>Settings</h1>
      </div>
      <div className={`set${section ? " open" : ""}`}>
        <nav className="set-nav" aria-label="Settings sections">
          {/* At 390 the top bar has no Account menu, so the account actions sit at the top of this list. */}
          <section className="set-account" aria-label="Account">
            <p className="set-account-who">Signed in on this browser</p>
            <div className="set-account-acts">
              <Link to="/settings/access">Your access tokens</Link>
              <button type="button" className="btn sm" onClick={() => api.signOut().finally(() => navigate("/signin"))}>Sign out</button>
            </div>
          </section>
          {SECTIONS.map((s) => (
            <Link key={s.key} to={`/settings/${s.key}`} aria-current={s.key === shown ? "page" : undefined}>
              {s.label}
              {s.key === "health" && healthBad && <span className="dot" aria-label="Problem found" />}
            </Link>
          ))}
          <Link to="/settings/log" className="set-log">System log</Link>
        </nav>
        <div className="set-main">
          {current ? (
            <>
              {section && <Link to="/settings" className="set-back">← Settings</Link>}
              {/* Keyed by the URL, so going from /settings to /settings/general starts a fresh form: "Leave" then really drops the edits (review-1123-437d0bd). */}
              <Body key={section ?? ""} section={shown} onDoctor={setFreshDoc} />
            </>
          ) : null}
        </div>
      </div>
      {leave && (
        <div className="scrim">
          <div className="dlg" ref={dlg} role="dialog" aria-modal="true" aria-labelledby="leave-q">
            <h2 id="leave-q">Leave without saving?</h2>
            <p className="muted sm">Your changes on this page will be lost.</p>
            <div className="row dlg-actions">
              <button type="button" className="btn ghost sm" onClick={() => setLeave(null)}>Stay</button>
              <button type="button" className="btn primary sm" onClick={() => { const go = leave; setLeave(null); go(); }}>Leave</button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}

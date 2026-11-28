import { useState, type ReactNode } from "react";
import { api } from "../api/index.ts";
import { navigate } from "../router.tsx";
import { Icon } from "../ui/Icon.tsx";
import { toProblem, type Problem } from "./LibrarySource.tsx";
import "../styles/start.css";

// First run (page 13). One card on the background, the app mark above it, no top bar or status line.
// One step: the password. The first library is added later, from the empty Dashboard. No starting workflow is made here: with
// none, Workflows shows its empty state, and the person makes one there.

export function Standalone({ children }: { children: ReactNode }) {
  return (
    <div className="start-page">
      <div className="start-mark">
        <span className="logo">
          <Icon name="film" />
        </span>
        syp
      </div>
      <div className="start-card">{children}</div>
    </div>
  );
}

export function Starting() {
  return (
    <Standalone>
      <p className="start-note" role="status">Starting up…</p>
    </Standalone>
  );
}

export function FirstRun() {
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);
  const canFinish = password.length > 0 && !busy;

  // One call: the password only. The library and a starting workflow come later, from the Dashboard and the workflows.
  const save = async () => {
    setBusy(true);
    setProblem(null);
    try {
      await api.postSetup({ account: { password } });
      navigate("/");
    } catch (e) {
      setProblem(toProblem(e));
    } finally {
      setBusy(false);
    }
  };

  const passwordProblem = problem?.field === "account.password" ? problem.message : null;

  return (
    <Standalone>
      <h1 className="start-title">Set up syp</h1>

      <section className="start-step" aria-labelledby="st-account">
        <h2 id="st-account"><span className="start-num">1</span> Account</h2>
        <div className="field">
          <label className="lbl" htmlFor="st-pw">Password</label>
          <input
            id="st-pw"
            className="inp"
            type="password"
            autoComplete="new-password"
            value={password}
            aria-invalid={passwordProblem ? true : undefined}
            aria-describedby={passwordProblem ? "st-pw-err" : "st-pw-hint"}
            onChange={(e) => {
              setPassword(e.target.value);
              setProblem(null);
            }}
          />
          {passwordProblem ? (
            <p id="st-pw-err" className="err" role="alert">{passwordProblem}</p>
          ) : (
            <p id="st-pw-hint" className="hint">8 characters or more.</p>
          )}
        </div>
      </section>

      {problem && !passwordProblem && <p className="err" role="alert">{problem.message}</p>}

      <div className="start-actions">
        <button type="button" className="btn primary" onClick={save} disabled={!canFinish}>
          Finish
        </button>
      </div>
    </Standalone>
  );
}

// Settings > Health on a real server: the sample banner shows only while settings is sample data, and the problem dot
// shows whenever settings is real and a check is bad. The node tests can't render the page, so these pin its source.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = () => readFileSync(new URL("./settings/SettingsPage.tsx", import.meta.url), "utf8");

test("the Health checks banner is gated on the settings group (real settings: no banner)", () => {
  assert.match(page(), /case "health": return <><SampleBanner group="settings" text=/);
});

test("the problem dot follows the settings group: real settings, and a bad check, shows it", () => {
  assert.match(page(), /const healthBad = !sampleOnly\("settings"\) && \(doctor\.data\?\.checks\.some\(\(c\) => c\.status === "bad"\)/);
});

// The page asks again while the server is starting (503 starting): the retry is wired in the page, not only in the helper.
test("the Health page retries while the server is starting: the effect calls retryWhileStarting with the status and reload", () => {
  const src = readFileSync(new URL("./settings/Health.tsx", import.meta.url), "utf8");
  assert.match(src, /useEffect\(\(\) => retryWhileStarting\(s\.code, s\.reload\), \[s\.code, s\.reload\]\);/);
});

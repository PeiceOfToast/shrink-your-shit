// The sample-data call sites. The node tests can't render the JSX, so each test reads the source and pins the line that
// makes the call site right: the banner is shown when sampleOnly says so, and the placeholders replace the screens.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = (rel: string) => readFileSync(new URL(rel, import.meta.url), "utf8");

test("SampleBanner shows only when sampleOnly says so (not inverted)", () => {
  assert.match(src("../ui/SampleBanner.tsx"), /if \(!sampleOnly\(group\)\) return null;/);
});

test("Workers and a worker are the Not built yet placeholder while the workers group is off; System log is always its own page", () => {
  const app = src("../app.tsx");
  assert.equal((app.match(/sampleOnly\("workers"\) \? <Placeholder title="Workers"/g) ?? []).length, 2);
  assert.doesNotMatch(app, /sampleOnly\("log"\)/);
  assert.match(app, /page = <SystemLog \/>;/);
});

test("Settings > Access is the real page on the real build: no placeholder, and the mock answers with the server's wording", () => {
  const page = src("../pages/settings/SettingsPage.tsx");
  assert.match(page, /case "access": return <><SampleBanner group="access" \/><Access \/><\/>;/);
  assert.doesNotMatch(page, /Not built yet\. Changing the password/);
  const mock = src("mockSettings.ts");
  assert.match(mock, /"There is no access token yet\."/);
  assert.match(mock, /"Use at most 72 bytes; fewer if the characters are wider\."/);
});

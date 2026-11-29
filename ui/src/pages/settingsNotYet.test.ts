// Settings > Connections on the real build (workshop row 482bc031): a title and "Not available yet", with no sample rows,
// no SampleBanner and no mock call. Notifications has its API now, so it shows its page on the real build.
// ?api=mock keeps the sample page for design review.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = () => readFileSync(new URL("./settings/SettingsPage.tsx", import.meta.url), "utf8");

test("Connections renders the not-yet line on the real build, and the sample page only under ?api=mock", () => {
  const src = page();
  assert.match(src, /case "connections": return isReal\("settings"\) \? <NotYet title="Connections" \/> : <><SampleBanner \/><Connections \/><\/>;/);
  assert.doesNotMatch(src, /sampleOnly\("settings"\) \?/);
});

test("the not-yet section makes no API call and says no sample data", () => {
  const src = readFileSync(new URL("./settings/NotYet.tsx", import.meta.url), "utf8");
  assert.match(src, /Not available yet\. This comes in a later update\./);
  assert.doesNotMatch(src, /api\.|useApi|Sample data|SampleBanner/);
});

// Notifications renders its real page on the real build (its API is wired); the sample banner and page are for ?api=mock.
test("Notifications shows its page on the real build, and the sample banner only under ?api=mock", () => {
  assert.match(page(), /case "notifications": return isReal\("settings"\) \? <Notifications \/> : <><SampleBanner \/><Notifications \/><\/>;/);
});

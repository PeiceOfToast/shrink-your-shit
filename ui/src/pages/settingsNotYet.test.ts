// Settings > Notifications and Connections on the real build (workshop row 482bc031): a title and "Not available yet",
// with no sample rows, no SampleBanner and no mock call. ?api=mock keeps the sample page for design review.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = () => readFileSync(new URL("./settings/SettingsPage.tsx", import.meta.url), "utf8");

test("Connections and Notifications render the not-yet line on the real build, and the sample page only under ?api=mock", () => {
  const src = page();
  assert.match(src, /case "connections": return isReal\("settings"\) \? <NotYet title="Connections" \/> : <><SampleBanner \/><Connections \/><\/>;/);
  assert.match(src, /case "notifications": return isReal\("settings"\) \? <NotYet title="Notifications" \/> : <><SampleBanner \/><Notifications \/><\/>;/);
  assert.doesNotMatch(src, /sampleOnly\("settings"\) \?/);
});

test("the not-yet section makes no API call and says no sample data", () => {
  const src = readFileSync(new URL("./settings/NotYet.tsx", import.meta.url), "utf8");
  assert.match(src, /Not available yet\. This comes in a later update\./);
  assert.doesNotMatch(src, /api\.|useApi|Sample data|SampleBanner/);
});

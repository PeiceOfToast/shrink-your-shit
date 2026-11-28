// Settings > Access on the real build (review2-911): the banner is gated on the access group, a made-up token is never
// shown unmarked, rotate shows the token its answer carries, and both changes say they sign out other devices.
// The page can't render in a node test, so these pin its source.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("the Access page has the sample banner gated on the access group, as Health does", () => {
  assert.match(src("./settings/SettingsPage.tsx"), /case "access": return <><SampleBanner group="access" \/><Access \/><\/>;/);
});

test("rotate shows the token its answer carries, not a re-read of it", () => {
  const page = src("./settings/Access.tsx");
  assert.match(page, /\(r\) => \{\s*setFresh\(r\.token\);/);
  assert.doesNotMatch(page, /tok\.reload\(\);/);
  assert.match(page, /const token = fresh \?\? tok\.data \?\? null;/);
});

test("the password change and the token rotate both say they sign out every other device", () => {
  const page = src("./settings/Access.tsx");
  assert.match(page, /Changing it signs out every other device\./);
  assert.match(page, /Rotating makes the old token stop working at once, and signs out every other device\./);
});

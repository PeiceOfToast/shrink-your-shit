import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// The job page's tab strip at phone width wraps like the Jobs tabs (draft-b.css .tabs), instead of scrolling
// sideways with its ends off the screen (sweep-6014d0d: "Summary" cut at the left, "History" off the right at 390).
test("the job tab strip wraps at phone width, with no sideways scroll on the .jd tabs", () => {
  const src = readFileSync(new URL("./JobDetail.tsx", import.meta.url), "utf8");
  const css = readFileSync(new URL("../styles/panels.css", import.meta.url), "utf8");
  assert.match(src, /<nav className="tabs" role="tablist" aria-label="Job sections">/);
  const phone = css.match(/@media \(max-width: 900px\) \{[\s\S]*?\n\}/g)?.find((b) => b.includes(".jd .tabs {")) ?? "";
  assert.ok(phone, "the 900px block holds the .jd tab rule");
  assert.match(phone, /\.jd \.tabs \{\s*flex-wrap: wrap;\s*\}/);
  assert.doesNotMatch(phone, /\.jd \.tabs \{[^}]*overflow-x/);
  assert.doesNotMatch(phone, /\.jd \.tabs \{[^}]*nowrap/);
});

// A step row's time sat flush with the card's edge at 390 (sweep-6014d0d, P3-5): the rows get side padding on the job page only.
test("the job page's steps rows keep their time 14 px from the card's edge at phone width", () => {
  const css = readFileSync(new URL("../styles/panels.css", import.meta.url), "utf8");
  const phone = css.match(/@media \(max-width: 900px\) \{[\s\S]*?\n\}/g)?.find((b) => b.includes(".jd .tabs {")) ?? "";
  assert.match(phone, /\.jd table\.tbl tr \{\s*padding-left: 14px;\s*padding-right: 14px;\s*\}/);
});

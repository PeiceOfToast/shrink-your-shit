import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// At 390 the Jobs head's Filter and Columns buttons stretched across the row (the shared .pagehead .btn grows), so Filter sat
// at the left and Columns in the middle. Only Jobs carries .jobs-head, and only the phone block stops the buttons growing.
test("the Jobs head is marked jobs-head, and at phone width its buttons keep their own width", () => {
  const src = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  const css = readFileSync(new URL("../styles/app.css", import.meta.url), "utf8");
  assert.equal((src.match(/className="pagehead jobs-head"/g) ?? []).length, 1);
  assert.match(src, /<button ref=\{filters\.btn\} type="button" className="btn ghost sm" aria-expanded=\{filters\.open\}/); // Filter opens its popover (Filter PR)
  assert.match(src, /<button ref=\{cols\.btn\} type="button" className="btn ghost sm" aria-expanded=\{cols\.open\} onClick=\{\(\) => \{ filters\.setOpen\(false\); cols\.setOpen\(\(o\) => !o\); \}\}>\s*Columns\s*<\/button>/); // Columns opens its menu (Columns PR)
  assert.match(css, /@media \(max-width:900px\)\{\.jobs-head \.btn\{flex:none\}\}/);
});

test("the jobs-head rule reaches no other page", () => {
  const pages = ["Dashboard", "Libraries", "Workers", "WorkerPage", "Workflows", "SystemLog", "Placeholder"].map(
    (p) => readFileSync(new URL(`./${p}.tsx`, import.meta.url), "utf8"),
  );
  for (const src of pages) assert.doesNotMatch(src, /jobs-head/);
});

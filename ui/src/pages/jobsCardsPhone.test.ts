import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// On Jobs at 390 the list's rows used the plain table rule (padding 10px 0), so the name, status and "When" value touched the card's
// edges and "0:01" broke onto its own line. The rows now take the worker's recent-jobs card rule, scoped to the Jobs table only.
test("the Jobs list's tables carry jobs-list, and at phone width their rows are the inset card", () => {
  const src = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  const css = readFileSync(new URL("../styles/app.css", import.meta.url), "utf8");
  assert.equal((src.match(/<table className="tbl jobs-list"/g) ?? []).length, 2, "the loading and the loaded table");
  assert.match(css, /@media \(max-width:900px\)\{\s*table\.tbl\.jobs-list tr\{display:flex;flex-wrap:wrap;column-gap:14px;row-gap:4px;padding:10px 14px\}/);
  assert.match(css, /table\.tbl\.jobs-list td\.full\{flex-basis:100%;min-width:0;overflow-wrap:anywhere\}/); // a long name with no spaces wraps (review2-1121-f1c21a4)
  assert.match(css, /table\.tbl\.jobs-list td\[data-l\]\{flex:none\}/);
});

// Review of #1121: the loading placeholder had no full class, so the flex row shrank it to 0 px; a long Result ran past the card.
test("the loading cell is full width, and a long Result wraps inside the card", () => {
  const src = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  const css = readFileSync(new URL("../styles/app.css", import.meta.url), "utf8");
  assert.match(src, /<td className="full" colSpan=\{colCount\}>\s*<span className="skel" \/>/); // spans the shown columns (Columns PR)
  assert.doesNotMatch(src, /<td colSpan=\{(6|colCount)\}>/);
  assert.match(css, /table\.tbl\.jobs-list td\[data-l="Result"\]\{flex:1 1 100%;min-width:0;overflow-wrap:anywhere\}/);
});

test("the jobs-list rule reaches no other page, and the Worker page's recent-jobs rule is unchanged", () => {
  const pages = ["Dashboard", "Libraries", "Workers", "WorkerPage", "Workflows", "SystemLog", "Placeholder"].map(
    (p) => readFileSync(new URL(`./${p}.tsx`, import.meta.url), "utf8"),
  );
  for (const src of pages) assert.doesNotMatch(src, /jobs-list/);
  const css = readFileSync(new URL("../styles/app.css", import.meta.url), "utf8");
  assert.match(css, /table\.tbl\.wk-jobs tr\{display:flex;flex-wrap:wrap;column-gap:14px;row-gap:4px;padding:10px 14px\}/);
});

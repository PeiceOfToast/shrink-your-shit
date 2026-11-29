// Settings > Connections (review-990): a refusal that names a field sits under that field, on save and on add.
// A refusal with no field stays in the general line. The page can't render in a node test: source pin.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("./Connections.tsx", import.meta.url), "utf8");

test("Connections reads save and add refusals with asProblem, not errText", () => {
  assert.ok((page.match(/asProblem\(e\)/g) ?? []).length >= 2, "save and add both call asProblem(e)");
  assert.match(page, /const r = asProblem\(e\);\s*setProblem\(r\.problem\);\s*setErr\(r\.text\);[\s\S]*const r = asProblem\(e\);\s*setProblem\(r\.problem\);\s*setErr\(r\.text\);/);
});

test("each field that the server can refuse passes its problem to its own row", () => {
  for (const f of ["url", "apiKey", "pathMappings", "kind"]) {
    assert.match(page, new RegExp(`field="${f}" problem=\\{problem\\}`), `field ${f} shows its refusal`);
  }
});

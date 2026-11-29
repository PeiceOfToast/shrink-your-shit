// Settings > Connections (review-990, review-fields): a refusal that names a field sits under that field, on save and on add.
// A refusal with no field stays in the general line, and editing a field clears its own refusal. The page can't render
// in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("./Connections.tsx", import.meta.url), "utf8");
// The add form is the function from "function AddConn" to "export function Connections".
const addForm = (page.split("function AddConn")[1] ?? "").split("export function Connections")[0];

test("Connections reads save and add refusals with asProblem, not errText", () => {
  assert.ok((page.match(/asProblem\(e\)/g) ?? []).length >= 2, "save and add both call asProblem(e)");
  assert.match(page, /const r = asProblem\(e\);\s*setProblem\(r\.problem\);\s*setErr\(r\.text\);[\s\S]*const r = asProblem\(e\);\s*setProblem\(r\.problem\);\s*setErr\(r\.text\);/);
});

test("each field the server can refuse passes its problem to its row, on the card and on the add form", () => {
  for (const f of ["url", "apiKey", "pathMappings"]) {
    assert.match(page, new RegExp(`field="${f}" problem=\\{problem\\}`), `card field ${f} shows its refusal`);
  }
  for (const f of ["kind", "url", "apiKey"]) {
    assert.match(addForm, new RegExp(`field="${f}" problem=\\{problem\\}`), `add-form field ${f} shows its refusal`);
  }
});

test("editing a field clears its own refusal, on the card and on the add form", () => {
  assert.match(page, /const touchMaps = \(next: PathMapping\[\]\) => \{\s*setProblem\(null\);/, "mapping edits clear the mapping refusal");
  assert.match(page, /onChange=\{\(e\) => \{ setUrl\(e\.target\.value\); setProblem\(null\); \}\}/, "card address clears its refusal");
  assert.match(page, /onChange=\{\(e\) => \{ setApiKey\(e\.target\.value\); setProblem\(null\); \}\}/, "card key clears its refusal");
  assert.match(addForm, /onChange=\{\(e\) => \{ setKind\(e\.target\.value as IntegrationKind\); setProblem\(null\); \}\}/, "add-form kind clears its refusal");
  assert.match(addForm, /onChange=\{\(e\) => \{ setUrl\(e\.target\.value\); setProblem\(null\); \}\}/, "add-form address clears its refusal");
  assert.match(addForm, /onChange=\{\(e\) => \{ setKey\(e\.target\.value\); setProblem\(null\); \}\}/, "add-form key clears its refusal");
});

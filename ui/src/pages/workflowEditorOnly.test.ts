// New workflow (brief workflow-editor-only): the editor shows every always-on rule the guided page showed, so nothing exists
// only on the guided page. The editor can't render in a node test: source pin.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const editor = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");

test("the editor's Save step says the guided page's always-on rule: never make anything worse", () => {
  assert.match(editor, /<p className="hint" style=\{\{ margin: "0 0 8px" \}\}>Always on: never make anything worse\.<\/p>/);
});

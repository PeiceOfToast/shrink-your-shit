// The settings Row gives its hint an id and points the control at it (review2-897 finding 1): a screen reader reads the
// hint with the field. The pages can't render in a node test, so these pin the component's source.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = () => readFileSync(new URL("./settings/parts.tsx", import.meta.url), "utf8");

test("the Row's hint has an id derived from the row's id", () => {
  assert.match(src(), /const hintId = id && hint \? `\$\{id\}-hint` : undefined;/);
  assert.match(src(), /<div className="hint" id=\{hintId\}>\{hint\}<\/div>/);
});

test("the control is described by the hint, where the row has an id and the control is one element", () => {
  const s = src();
  assert.match(s, /hintId && isValidElement\(children\) \? cloneElement\(children as ReactElement<\{ "aria-describedby"\?: string \}>, \{ "aria-describedby": hintId \}\) : children;/);
  assert.match(s, /\{control\}/);
});

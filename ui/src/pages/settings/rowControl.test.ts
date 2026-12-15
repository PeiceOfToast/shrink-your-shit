// The description a Row gives its control, rendered (react-dom/server) and read off the markup: the attribute is on the
// input, not in the source. Row itself is JSX, so the node test renders the helper Row calls.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describeControl } from "./rowControl.ts";

test("the input carries the hint's id as aria-describedby", () => {
  const html = renderToStaticMarkup(createElement("div", null, describeControl(createElement("input", { id: "p-par" }), "p-par-hint")));
  assert.match(html, /<input[^>]*aria-describedby="p-par-hint"/);
});

test("a control that already has a description keeps it: the hint is joined after it", () => {
  const html = renderToStaticMarkup(createElement("div", null, describeControl(createElement("input", { "aria-describedby": "x-desc" }), "p-par-hint")));
  assert.match(html, /<input[^>]*aria-describedby="x-desc p-par-hint"/);
});

test("no hint id, or more than one element, leaves the control as it is", () => {
  const plain = renderToStaticMarkup(createElement("div", null, describeControl(createElement("input"), undefined)));
  assert.doesNotMatch(plain, /aria-describedby/);
  const two = renderToStaticMarkup(createElement("div", null, describeControl([createElement("input", { key: "a" }), createElement("input", { key: "b" })], "p-par-hint")));
  assert.doesNotMatch(two, /aria-describedby/);
});

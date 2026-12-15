import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { passText, progressLine } from "./job.ts";
import { parseProgressFrame } from "../api/progressLive.ts";

const at1420 = new Date(2026, 10, 26, 14, 20).getTime();

test("passText says which pass of a two-pass encode, and nothing for one pass", () => {
  assert.equal(passText({ pass: 1, passes: 2 }), "Pass 1 of 2");
  assert.equal(passText({ pass: 2, passes: 2 }), "Pass 2 of 2");
  assert.equal(passText({}), null);
  assert.equal(passText({ pass: 1, passes: 1 }), null);
  assert.equal(passText(null), null);
});

test("the dashboard's progress line starts with the pass during a two-pass encode", () => {
  assert.equal(progressLine({ etaMs: 240_000, pass: 1, passes: 2 }, "CPU (x265)", at1420), "Pass 1 of 2 · 4 min left (done about 14:24) · CPU (x265)");
  assert.equal(progressLine({ etaMs: 240_000 }, "CPU (x265)", at1420), "4 min left (done about 14:24) · CPU (x265)");
  assert.equal(progressLine({ etaMs: null, pass: 2, passes: 2 }, null, at1420), "Pass 2 of 2");
});

test("a progress frame keeps pass and passes only when both are whole numbers", () => {
  const base = { jobId: "j1", pct: 25, speed: 1, etaMs: 1000 };
  const two = parseProgressFrame({ ...base, pass: 1, passes: 2 });
  assert.equal(two?.pass, 1);
  assert.equal(two?.passes, 2);
  const one = parseProgressFrame(base);
  assert.ok(one && !("pass" in one) && !("passes" in one));
  const bad = parseProgressFrame({ ...base, pass: "1", passes: 2 });
  assert.ok(bad && !("pass" in bad) && !("passes" in bad));
});

test("the job panel's running line shows the pass between the percent and the time left", () => {
  const src = readFileSync(new URL("../pages/JobDetail.tsx", import.meta.url), "utf8");
  assert.match(src, /\[formatPct\(shownPct\), passText\(job\.progress\), timeLeft\(d\.timeLeftMs\) \?\? "—"\]\.filter\(Boolean\)\.join\(" · "\)/);
});

test("the Two passes checkbox shows the server's description as its hint", () => {
  const src = readFileSync(new URL("../pages/FlowEditor.tsx", import.meta.url), "utf8");
  assert.match(src, /form\.schema\.properties\[field\]\?\.description/);
  assert.match(src, /twoPassHint=\{helpOf\("video", "twoPass"\)\}/);
  assert.match(src, /<Row label="Variable bitrate" hint=\{twoPassHint\}>/);
});

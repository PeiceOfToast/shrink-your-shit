// The Workers list summary and the Encoders section's words (format/encoders.ts), with the list's source pinned.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import type { WorkerEncoder } from "../api/types.ts";
import { codecLabel, countedSlots, countedTotal, effectiveSlots, encoderSummary, filesAtOnce, formEncoders, statusWords } from "./encoders.ts";

const enc = (family: WorkerEncoder["family"], slots: number, status: WorkerEncoder["status"] = "ok"): WorkerEncoder => ({
  family,
  label: family,
  device: null,
  status,
  reason: null,
  codecs: [],
  slots,
});

test("the list column names the families with files at once, in preference order", () => {
  assert.equal(encoderSummary([enc("nvenc", 2), enc("qsv", 1), enc("cpu", 0)]), "NVENC 2 · QSV 1");
  assert.equal(encoderSummary([enc("qsv", 2), enc("nvenc", 0), enc("cpu", 1)]), "QSV 2 · CPU 1");
  assert.equal(encoderSummary([enc("vaapi", 3), enc("amf", 1), enc("cpu", 0)]), "VA-API 3 · AMF 1");
});

test("the list says Off when every family is at 0, and Not reported yet before the worker sends its families", () => {
  assert.equal(encoderSummary([enc("nvenc", 0), enc("cpu", 0)]), "Off");
  assert.equal(encoderSummary([]), "Not reported yet");
});

test("the page's total counts only families whose test passed: failing and untested count 0", () => {
  const encs = [enc("nvenc", 2, "failing"), enc("qsv", 1), enc("amf", 2, "untested"), enc("cpu", 0)];
  const rows = formEncoders(encs); // failing goes to 0 in the form; untested keeps its 2
  assert.deepEqual(rows.map((r) => r.slots), [0, 1, 2, 0]);
  assert.equal(countedTotal(rows, encs), 1);
  assert.equal(countedTotal([], []), 0);
});

test("an untested family keeps its saved slots in the form but counts 0 in the summary, the total and the list", () => {
  const untested = enc("amf", 2, "untested");
  assert.equal(effectiveSlots(untested), 2);
  assert.equal(countedSlots(untested), 0);
  assert.equal(encoderSummary([untested, enc("qsv", 1)]), "QSV 1");
  assert.equal(encoderSummary([untested]), "Off");
  assert.equal(filesAtOnce({ local: true, encoders: [untested, enc("qsv", 1)] }), 1);
  assert.equal(filesAtOnce({ local: false, encoders: [untested] }), 0);
});

test("a remote worker shows 1 file at once when any family has slots, 0 when all are off; this computer keeps the sum", () => {
  const three = [enc("nvenc", 2), enc("qsv", 1), enc("cpu", 0)];
  assert.equal(filesAtOnce({ local: true, encoders: three }), 3);
  assert.equal(filesAtOnce({ local: false, encoders: three }), 1);
  assert.equal(filesAtOnce({ local: false, encoders: [enc("cpu", 0)] }), 0);
});

test("a failing family counts as 0 everywhere: its effective slots, the form's start, the summary and the list", () => {
  const failing = { ...enc("nvenc", 2, "failing"), reason: "Driver too old." };
  assert.equal(effectiveSlots(failing), 0);
  assert.equal(effectiveSlots(enc("qsv", 1)), 1);
  // The form starts each row at its effective slots, so the stepper and Save send 0 for the failing family.
  assert.deepEqual(formEncoders([failing, enc("qsv", 1)]), [
    { family: "nvenc", slots: 0 },
    { family: "qsv", slots: 1 },
  ]);
  assert.equal(encoderSummary([failing, enc("qsv", 1), enc("cpu", 0)]), "QSV 1");
  assert.equal(encoderSummary([failing, enc("cpu", 0)]), "Off");
  assert.equal(filesAtOnce({ local: true, encoders: [failing, enc("qsv", 1)] }), 1);
  assert.equal(filesAtOnce({ local: false, encoders: [failing, enc("qsv", 1)] }), 1);
  assert.equal(filesAtOnce({ local: false, encoders: [failing] }), 0);
});

test("codec names read as HEVC, H.264 and AV1 whatever the family", () => {
  assert.equal(codecLabel("hevc_qsv"), "HEVC");
  assert.equal(codecLabel("libx265"), "HEVC");
  assert.equal(codecLabel("h264_nvenc"), "H.264");
  assert.equal(codecLabel("libx264"), "H.264");
  assert.equal(codecLabel("libsvtav1"), "AV1");
  assert.equal(codecLabel("vp9"), "vp9");
});

test("status is words and an icon, never colour alone", () => {
  assert.deepEqual(statusWords("ok"), { icon: "✓", text: "Works" });
  assert.deepEqual(statusWords("failing"), { icon: "✗", text: "Failing" });
  assert.deepEqual(statusWords("untested"), { icon: "○", text: "Not tested" });
});

test("the Workers list shows the encoder summary in its column and on a phone line", () => {
  const list = readFileSync(new URL("../pages/Workers.tsx", import.meta.url), "utf8");
  assert.match(list, /<td className="wk-gpu">\{encoderSummary\(w\.encoders\)\}<\/td>/);
  assert.match(list, /\{encoderSummary\(w\.encoders\)\}/);
  assert.match(list, /<th>Encoders<\/th>/);
  assert.doesNotMatch(list, /None found|w\.gpu\.name/);
});

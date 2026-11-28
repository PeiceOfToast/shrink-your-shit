// Drift test: the editor's table (flowFields.ts) against the step definitions golden. Per step: the same fields, the
// same choices (values and labels, in order), and the same defaults. Every difference is listed in one failure.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createDraft, getFlow, putDraft } from "../api/mockFlow.ts";
import { DRAWN, greyedChoices, offeredChoices, valueGreys, nextOpenStep } from "./flowFields.ts";
import { answersToFlow, checkFlow, DEFAULT_ANSWERS } from "../api/mockFlow.ts";
import { STEP_DEFINITIONS } from "../api/fixtures/stepDefinitions.ts";

// The golden is the server's GET /api/v2/step-definitions (internal/api/testdata/contract, from #834).
const GOLDEN = new URL("../../../internal/api/testdata/contract/step-definitions.json", import.meta.url);
interface Prop {
  default?: unknown;
  "x-ui": { choices?: { value: string | number | null; label: string }[] };
}
interface Def {
  type: keyof typeof DRAWN;
  form: { schema: { properties: Record<string, Prop> } };
}
const defs = (JSON.parse(readFileSync(GOLDEN, "utf8")) as { body: Def[] }).body;

for (const def of defs) {
  test(`${def.type} matches the step definitions golden`, () => {
    const drawn = DRAWN[def.type];
    const props = def.form.schema.properties;
    const problems: string[] = [];
    if (!drawn) problems.push("no editor table for this step");
    else {
      const have = [...drawn.fields].sort();
      const want = Object.keys(props).sort();
      const missing = want.filter((k) => !have.includes(k));
      const extra = have.filter((k) => !want.includes(k));
      if (missing.length) problems.push(`fields missing from the editor: ${missing.join(", ")}`);
      if (extra.length) problems.push(`fields the golden does not have: ${extra.join(", ")}`);
      for (const key of Object.keys(drawn.choices)) if (!(key in props)) problems.push(`${key}: choices for a field the golden does not have`);
      for (const [key, prop] of Object.entries(props)) {
        const wantChoices = prop["x-ui"].choices?.map((c) => ({ value: c.value, label: c.label })) ?? null;
        const haveChoices = drawn.choices[key] ?? null;
        if (JSON.stringify(haveChoices) !== JSON.stringify(wantChoices)) {
          problems.push(`${key}: choices ${JSON.stringify(haveChoices)} vs golden ${JSON.stringify(wantChoices)}`);
        }
        if (!(key in drawn.defaults)) problems.push(`${key}: no default in the editor table`);
        else if (JSON.stringify(drawn.defaults[key] ?? null) !== JSON.stringify(prop.default ?? null)) {
          problems.push(`${key}: default ${JSON.stringify(drawn.defaults[key] ?? null)} vs golden ${JSON.stringify(prop.default ?? null)}`);
        }
      }
    }
    assert.deepEqual(problems, [], `${def.type}: ${problems.length} difference(s)`);
  });
}

// The mock serves a copy of the golden; the copy must be the golden, so the editor is checked against what the mock serves.
test("the mock serves a copy of the golden", () => {
  assert.deepEqual(STEP_DEFINITIONS, defs);
});

// A choice the definitions grey out, by key, with the server's reason.
test("greyedChoices reads available: false and its reason", () => {
  const def = {
    form: {
      schema: {
        properties: {
          rateControl: {
            "x-ui": {
              choices: [
                { value: null, label: "Quality", available: true },
                { value: "vbr", label: "Variable bitrate", available: false, why: "Not with AV1" },
              ],
            },
          },
        },
      },
    },
  };
  assert.deepEqual(greyedChoices(def, "rateControl"), { vbr: "Not with AV1" });
  assert.deepEqual(greyedChoices(def, "missing"), {});
});

// A stored value no choice matches is shown as one more option, not swapped for the first choice.
test("offeredChoices keeps a stored value no choice matches", () => {
  const hdr = DRAWN["video.convert"].choices.hdr;
  const gone = offeredChoices(hdr, "sdr");
  assert.equal(gone.stale, "sdr");
  assert.equal(gone.options.length, hdr.length + 1);
  assert.equal(gone.options[gone.options.length - 1].label, "sdr (no longer offered)");
  assert.equal(offeredChoices(hdr, "keep").stale, null);
  assert.equal(offeredChoices(hdr, "keep").options, hdr);
  // A number choice matches its string key, and an unset stored value that no choice holds is shown as "none".
  assert.equal(offeredChoices(DRAWN["video.convert"].choices.bitDepth, 8).stale, null);
  assert.equal(offeredChoices(DRAWN["video.convert"].choices.bitDepth, 12).stale, "12");
  assert.equal(offeredChoices(hdr, null).options[hdr.length].label, "none (no longer offered)");
});

// The editor greys a choice the check rules out for its value: Colour depth 10 with H.264 (the server's video.bitdepth_h264).
test("Colour depth 10 is greyed with the server's sentence for H.264, and not for HEVC", () => {
  const withVideo = (format: string) => {
    const flow = answersToFlow(DEFAULT_ANSWERS, { name: "Grey", description: "" });
    flow.steps[0].settings = { ...flow.steps[0].settings, format, bitDepth: 10 };
    return checkFlow(flow).disabled;
  };
  const why = "10-bit H.264 plays on few devices, so it isn't offered. Pick HEVC or AV1 for 10-bit.";
  assert.deepEqual(valueGreys(withVideo("h264"), "video", "bitDepth"), { "10": why });
  assert.deepEqual(valueGreys(withVideo("hevc"), "video", "bitDepth"), {});
});

test("one step card is open at a time: a click opens a closed card, closes the open one, and switches to another", () => {
  assert.equal(nextOpenStep("video", "audio"), "audio", "another card: it opens and the open one closes");
  assert.equal(nextOpenStep("video", "video"), null, "the open card closes");
  assert.equal(nextOpenStep(null, "save"), "save", "none open: the clicked card opens");
});

test("the editor uses the one-open helper, and shows a summary only on a closed card", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  assert.match(src, /onClick=\{\(\) => setOpen\(nextOpenStep\(open, stepId\)\)\}/);
  assert.match(src, /\{!isOpen && <span className="wf-step-sum">\{summary\}<\/span>\}/);
  assert.match(src, /<div className="wf-steps-label">Steps<\/div>/);
});

test("the editor's fixes from the audit: the fps wording, the fallback select, picture size chips, the advanced note, the preset fill, the save dot, and the icons", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  assert.match(src, /48 fps and above \(\+40%\)/);
  assert.doesNotMatch(src, /50–60 fps/);
  assert.match(src, /widget="select"\s*\n\s*label="If the graphics card can't do it"/);
  assert.doesNotMatch(src, /widget="select" label="Picture size"/);
  assert.match(src, /Advanced is set: \{rate === "vbr" \? "Variable bitrate" : "Constant bitrate"\}/);
  assert.match(src, /maxMbps: Math\.round\(avg \* 1\.5 \* 10\) \/ 10/);
  assert.match(src, /Save as a draft\s*\n\s*\{dirty && <span className="wf-dirty"/);
  assert.match(src, /<Icon name="flask" \/> Try on one file/);
  assert.match(src, /<Icon name="settings" \/> <span className="wf-fs-title">Flow settings<\/span>/);
});

test("a new workflow started from a starter takes the starter's name (the editor; the guided page is its own PR)", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  assert.match(src, /if \(detail && detail\.guided && !row\) name = detail\.name;/);
});

test("after Publish the page says what happens next and does not jump to the list", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  assert.match(src, /setPublished\(true\);/);
  assert.match(src, /Published\. Files in \{initial\.usedBy\.length > 0 \? initial\.usedBy\.join\(", "\) : "your libraries"\} are looked at again at the next scan; Scan again on Libraries does it now\./);
  assert.doesNotMatch(src, /navigate\("\/workflows"\);\s*\n\s*\} catch \(e\) \{\s*\n\s*setErr/);
});


test("one unsaved dot only: the Save as a draft button's; the CSS keeps one dot rule; publishing clears it", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  const css = readFileSync(new URL("../styles/workflows.css", import.meta.url), "utf8");
  assert.equal((src.match(/className="wf-dirty"/g) ?? []).length, 1, "one dot in the editor");
  assert.equal((css.match(/^\.wf-dirty \{/gm) ?? []).length, 1, "one dot rule in the CSS");
  assert.match(src, /setDirty\(false\);\s*\n\s*setPublished\(true\);/);
});

test("a preset already chosen fills At most at 1.5 x its average when the mode becomes VBR", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  assert.match(src, /const avg = v === "vbr" && recLine && \(level === "low" \|\| level === "medium" \|\| level === "high"\) \? recLine\[level\] : null;/);
  assert.match(src, /set\(\{ rateControl: v, \.\.\.\(avg != null \? \{ maxMbps: Math\.round\(avg \* 1\.5 \* 10\) \/ 10 \} : \{\}\) \}\);/);
});

test("the head: the back link sits beside the title (not above it), and the title and the buttons share one band", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  const css = readFileSync(new URL("../styles/workflows.css", import.meta.url), "utf8");
  assert.match(src, /<div className="wf-head-main">\s*\n\s*<button type="button" className="wf-back"/);
  assert.match(src, /<div className="wf-head-text">/);
  assert.match(css, /\.wf-head \{ display: flex; align-items: center;/);
});

test("publishing re-reads the draft's revision, and moves the address bar to the published workflow (the two review blockers)", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  assert.match(src, /const publishedId = await publishFlowOnce\(/);
  assert.match(src, /api\s*\n?\s*\.getFlow\(publishedId\)\s*\n?\s*\.then\(\(fresh\) => setRev\(fresh\.rev\)\)/);
  assert.doesNotMatch(src, /await\s+api\s*\n?\s*\.getFlow\(publishedId\)/);
  assert.match(src, /replaceUrl\(`\/workflows\/\$\{publishedId\}`\);/);
});

test("the small fixes: the Flow settings line without a dangling separator, Blank keeps its name, the open numeral on the page background, At most refilled after a size change", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  const css = readFileSync(new URL("../styles/workflows.css", import.meta.url), "utf8");
  assert.match(src, /flow\.description \? `\$\{flow\.name\} · \$\{flow\.description\}` : flow\.name/);
  assert.match(css, /\.wf-step\.open \.wf-num \{ background: var\(--accent\); border-color: var\(--accent\); color: var\(--bg\); \}/);
  assert.match(src, /fillAfterSize\.current = true;/);
  assert.match(src, /set\(\{ maxMbps: Math\.round\(recLine\[level\] \* 1\.5 \* 10\) \/ 10 \}\);/);
});

test("the first Save of a new workflow keeps the typed name: the saved draft carries it, and the page's revision is the created one", async () => {
  const base = (await getFlow("shrink-videos")).flow;
  const typed = { ...base, name: "Typed name" };
  const created = await createDraft({ name: "Typed name", flow: typed });
  const saved = await putDraft(created.id, typed, created.rev);
  assert.equal((await getFlow(created.id)).flow.name, "Typed name");
  assert.equal(saved.rev, created.rev + 1);
  await assert.rejects(putDraft(created.id, typed, created.rev), "a second save with the old revision is refused: the page must hold the new one");
});

test("the editor's first Save stays on the page: no navigate to the created draft (the remount showed the starter's flow)", () => {
  const src = readFileSync(new URL("./FlowEditor.tsx", import.meta.url), "utf8");
  assert.doesNotMatch(src, /navigate\(`\/workflows\/\$\{created\.id\}`\)/);
  assert.match(src, /setRev\(created\.rev\);\s*\n\s*setDirty\(false\);\s*\n\s*replaceUrl\(`\/workflows\/\$\{created\.id\}`\);/);
});


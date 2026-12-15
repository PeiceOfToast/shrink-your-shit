import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { getJobNeighbours, getJobs } from "../api/mock.ts";

// Both #1132 reviews (090d468): the job panel kept only ?state=, so Close, Back and ‹ › dropped the filters, and ‹ ›
// could walk to a job outside them. Typing a date added a history entry per keystroke. Filter and Columns could be open
// at once from the keyboard.
const src = (p: string) => readFileSync(new URL(p, import.meta.url), "utf8");

test("the panel keeps the list's whole query and sends its filters to the neighbours", () => {
  const panel = src("./JobDetail.tsx");
  assert.match(panel, /const filterQs = listQuery\(\(listState \?\? "all"\) as JobState \| "all", listFilters\);/);
  assert.match(panel, /api\.getJobNeighbours\(id, listState \?\? "all", nbFilters\), \[id, filterQs\]/);
  assert.doesNotMatch(panel, /`\?state=\$\{listState\}`/);
  assert.match(src("../api/real/jobs.ts"), /\/neighbours` \+ query\(\{ state, \.\.\.f \}\)/);
});

test("the mock's neighbours walk the filtered list", async () => {
  const lib = (await getJobs({})).items[0];
  const { items } = await getJobs({ library: "movies" });
  assert.ok(items.length >= 2, "fixture needs two jobs in the library");
  const nb = await getJobNeighbours(items[0].id, "all", { library: "movies" });
  assert.equal(nb.next, items[1].id);
  for (const id of [nb.prev, nb.next]) if (id) assert.ok(items.some((j) => j.id === id), `${id} is in the filtered list`);
  assert.ok(lib);
});

test("dates replace the URL, the lists use the app's fields, and only one menu opens", () => {
  const jobs = src("./Jobs.tsx");
  assert.match(jobs, /const setDay = \(next: Partial<Filters>\) => \{\s*history\.replaceState\(null, "", `\/jobs\$\{listQuery\(state, \{ \.\.\.f, \.\.\.next \}\)\}`\);/);
  assert.match(jobs, /<input className="inp" type="date" value=\{f\.from\} onChange=\{\(e\) => setDay\(\{ from: e\.target\.value \}\)\} \/>/);
  assert.match(jobs, /<input className="inp" type="date" value=\{f\.to\} onChange=\{\(e\) => setDay\(\{ to: e\.target\.value \}\)\} \/>/);
  assert.equal((jobs.match(/<select className="sel" value=\{f\./g) ?? []).length, 3);
  assert.match(jobs, /onClick=\{\(\) => \{ cols\.setOpen\(false\); filters\.setOpen\(\(o\) => !o\); \}\}/);
  assert.match(jobs, /onClick=\{\(\) => \{ filters\.setOpen\(false\); cols\.setOpen\(\(o\) => !o\); \}\}/);
});

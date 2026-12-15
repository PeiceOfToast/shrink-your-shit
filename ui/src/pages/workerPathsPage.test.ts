// Page 10's libraries (#997 real build): a refusal of the libraries save shows under its row, and leaving the page stops
// every folder-test wait. The page can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("./WorkerPage.tsx", import.meta.url), "utf8");

test("a libraries refusal goes to the row that was sent, by its index in the sent list", () => {
  assert.match(page, /else if \(e instanceof ApiError && e\.field\?\.startsWith\("libraries\["\)\) setLibProblem\(\{ field: e\.field, message: e\.message \}\);/);
  assert.match(page, /const list = tickedList\(\);\s*setLibSent\(list\);\s*run\(\(\) => api\.patchWorker\(id, \{ libraries: list \}\)/);
  assert.match(page, /const libProblemId = problemIdx \? libSent\[Number\(problemIdx\[1\]\)\]\?\.libraryId : undefined;/);
  assert.match(page, /\{libProblem && libProblemId === l\.id && \(/);
});

test("the libraries save sends each ticked library's id, path and mode", () => {
  assert.match(page, /\.map\(\(\[libraryId, l\]\) => \(\{ libraryId, workerPath: l\.workerPath\.trim\(\), mode: l\.mode \}\)\);/);
});

test("leaving the page stops every folder-test wait, and each library's test has its own stop", () => {
  assert.match(page, /useEffect\(\(\) => \(\) => Object\.values\(stops\.current\)\.forEach\(\(c\) => c\.abort\(\)\), \[\]\);/);
  assert.match(page, /stops\.current\[libraryId\]\?\.abort\(\);\s*const stop = new AbortController\(\);\s*stops\.current\[libraryId\] = stop;/);
  assert.match(page, /\.then\(\(\) => api\.waitForPathTest\(id, libraryId, stop\.signal\)\)/);
});

test("editing a library row clears the refusal that belongs to it, on its tick and its path", () => {
  // Each handler clears the row's refusal right after its own update.
  const ticked = "setLibForm({ ...libForm, [l.id]: { ...row, ticked: e.target.checked } });";
  const path = "setLibForm({ ...libForm, [l.id]: { ...row, workerPath: e.target.value } });";
  const clear = "if (libProblemId === l.id) setLibProblem(null);";
  assert.ok(page.includes(`${ticked}\n                      ${clear}`), "a tick clears its row's refusal");
  assert.ok(page.includes(`${path}\n                      // Editing the row answers its refusal: the sentence goes, so the person can save again.\n                      ${clear}`), "a path edit clears its row's refusal");
});

test("an untested row shows the server's reason, muted, not red (no folder set: files go by transfer)", () => {
  assert.match(page, /const untestedNote = row\.ticked && t\.state === "untested" && t\.message && !waitingForSave;/);
  assert.match(page, /const sendFiles = row\.ticked && !row\.workerPath\.trim\(\) && !untestedNote;/);
  assert.match(page, /\{\(failed \|\| untestedNote \|\| waitingForSave \|\| sendFiles\) && \(/);
  assert.match(page, /\{untestedNote && <span className="muted">\{t\.message\}<\/span>\}/);
});

test("?libraries=1 scrolls to the libraries once per arrival, after the cards above load, not on every reload", () => {
  assert.match(page, /if \(!wantsLibraries \|\| !pageReady \|\| scrolledFor\.current === wId\) return;/);
  assert.match(page, /const pageReady = !!wId && !libs\.loading && !jobs\.loading;/);
  assert.doesNotMatch(page, /\}, \[w, wantsLibraries\]\);/);
});

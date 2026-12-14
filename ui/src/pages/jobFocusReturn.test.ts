import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { rememberJobToFocus, takeJobToFocus } from "./returnFocus.ts";

// Closing a job's panel returns focus to its row (Plan page 02): the panel remembers its job, the list focuses that row when it is back.
test("a remembered job id is handed out once, then forgotten", () => {
  assert.equal(takeJobToFocus(), null);
  rememberJobToFocus("job-3");
  assert.equal(takeJobToFocus(), "job-3");
  assert.equal(takeJobToFocus(), null);
});

test("the panel remembers its job on Close and on Back to jobs", () => {
  const src = readFileSync(new URL("./JobDetail.tsx", import.meta.url), "utf8");
  assert.match(src, /const close = \(\) => \{\s*rememberJobToFocus\(id\);\s*navigate\(`\/jobs\$\{filterQs\}`\);\s*\};/);
  assert.match(src, /onClick=\{\(\) => \{ rememberJobToFocus\(id\); navigate\(`\/jobs\$\{filterQs\}`\); \}\}>Back to jobs/);
  assert.match(src, /import \{ rememberJobToFocus, takeJobToFocus \} from "\.\/returnFocus\.ts";/);
  // Opening a panel drops a remembered id no list used (review2-1126-109676a: Escape on j3, leave Jobs, open j1).
  assert.match(src, /useEffect\(\(\) => \{\s*takeJobToFocus\(\);[^\n]*\n\s*titleRef\.current\?\.focus\(\);\s*\}, \[id\]\);/);
});

test("the list tags each row with its job id and focuses the remembered row once it is back", () => {
  const src = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  assert.match(src, /<tr className="row-link" data-job-id=\{j\.id\} tabIndex=\{0\}/);
  assert.match(src, /useEffect\(\(\) => \{\s*if \(pathname !== "\/jobs" \|\| \(!page\.data && !page\.error\)\) return;\s*const id = takeJobToFocus\(\);\s*if \(id && page\.data\) document\.querySelector<HTMLElement>\(`tr\[data-job-id="\$\{id\}"\]`\)\?\.focus\(\);\s*\}, \[page\.data, page\.error, pathname\]\);/);
});

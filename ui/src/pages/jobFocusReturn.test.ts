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
  assert.match(src, /import \{ rememberJobToFocus \} from "\.\/returnFocus\.ts";/);
});

test("the list tags each row with its job id and focuses the remembered row once it is back", () => {
  const src = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  assert.match(src, /<tr className="row-link" data-job-id=\{j\.id\} tabIndex=\{0\}/);
  assert.match(src, /useEffect\(\(\) => \{\s*if \(!page\.data\) return;\s*const id = takeJobToFocus\(\);\s*if \(id\) document\.querySelector<HTMLElement>\(`tr\[data-job-id="\$\{id\}"\]`\)\?\.focus\(\);\s*\}, \[page\.data, pathname\]\);/);
});

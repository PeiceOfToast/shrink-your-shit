import { test } from "node:test";
import assert from "node:assert/strict";
import type { Library } from "../api/types.ts";
import { libraryStatus } from "./libraryStatus.ts";

const scanning = (over: Partial<Library>) => ({ status: "scanning", ...over }) as Library;

test("a scan shows its whole percent, with a no-break space before the %", () => {
  assert.equal(libraryStatus(scanning({ scanPct: 36.4821 })).label, "Scanning · 36 %");
});

test("a scan with no percent yet says only Scanning, never 0 %", () => {
  assert.equal(libraryStatus(scanning({})).label, "Scanning");
});

test("a scan at 0% says only Scanning, the same as no percent yet", () => {
  assert.equal(libraryStatus(scanning({ scanPct: 0 })).label, "Scanning");
});

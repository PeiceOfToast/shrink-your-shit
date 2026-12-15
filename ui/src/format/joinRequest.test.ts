import { test } from "node:test";
import assert from "node:assert/strict";
import { joinRequestFacts } from "./joinRequest.ts";
import { clock } from "./time.ts";

const base = { id: "j1", name: "Worker-004", address: "192.168.1.20", hostname: "den-pc", os: "linux", arch: "amd64", version: "rebuild-851cc623", requestedAt: "2026-12-06T14:02:00Z" };

// Local time, so the day names match whatever zone the test runs in.
const now = new Date(2026, 11, 6, 16, 0).getTime();

test("a request is titled by its hostname, with its platform, encoders and the time it asked", () => {
  const f = joinRequestFacts({ ...base, encoders: ["qsv", "cpu"] }, Date.parse(base.requestedAt));
  assert.equal(f.title, "den-pc");
  assert.equal(f.platform, "linux/amd64");
  assert.equal(f.encoders, "Intel Quick Sync, Processor");
  assert.equal(f.asked, `asked ${clock(base.requestedAt)}`);
});

test("a request asked today shows the clock only; one asked on another day names the day", () => {
  const today = new Date(2026, 11, 6, 14, 2).toISOString();
  const yesterday = new Date(2026, 11, 5, 14, 2).toISOString();
  const earlier = new Date(2026, 11, 3, 14, 2).toISOString();
  assert.equal(joinRequestFacts({ ...base, requestedAt: today, encoders: [] }, now).asked, "asked 14:02");
  assert.equal(joinRequestFacts({ ...base, requestedAt: yesterday, encoders: [] }, now).asked, "asked yesterday 14:02");
  assert.equal(joinRequestFacts({ ...base, requestedAt: earlier, encoders: [] }, now).asked, "asked 3 Dec 14:02");
});

test("a request with no hostname falls back to the name it gave itself, and no encoders says so", () => {
  const f = joinRequestFacts({ ...base, hostname: "", encoders: [] });
  assert.equal(f.title, "Worker-004");
  assert.equal(f.encoders, "No encoders");
});

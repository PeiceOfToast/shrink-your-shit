import { test } from "node:test";
import assert from "node:assert/strict";
import { joinRequestFacts } from "./joinRequest.ts";
import { clock } from "./time.ts";

const base = { id: "j1", name: "Worker-004", address: "192.168.1.20", hostname: "den-pc", os: "linux", arch: "amd64", version: "rebuild-851cc623", requestedAt: "2026-12-06T14:02:00Z" };

test("a request is titled by its hostname, with its platform, encoders and the time it asked", () => {
  const f = joinRequestFacts({ ...base, encoders: ["qsv", "cpu"] });
  assert.equal(f.title, "den-pc");
  assert.equal(f.platform, "linux/amd64");
  assert.equal(f.encoders, "Intel Quick Sync, Processor");
  assert.equal(f.asked, `asked ${clock("2026-12-06T14:02:00Z")}`);
});

test("a request with no hostname falls back to the name it gave itself, and no encoders says so", () => {
  const f = joinRequestFacts({ ...base, hostname: "", encoders: [] });
  assert.equal(f.title, "Worker-004");
  assert.equal(f.encoders, "No encoders");
});

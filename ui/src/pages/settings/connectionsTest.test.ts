// Settings > Connections: Test reports on what the card shows, not on the saved values alone (the row
// after review of #990). The card can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("./Connections.tsx", import.meta.url), "utf8");
const card = (page.split("function ConnRow")[1] ?? "").split("function AddConn")[0];

test("Test sends the card's address, key and mappings for that test only", () => {
  assert.match(card, /api\.testIntegration\(\{ id: c\.id, url, \.\.\.\(apiKey \? \{ apiKey \} : \{\}\), pathMappings: maps \}\)/);
});

test("Test refuses an empty address on the card without sending anything", () => {
  assert.match(card, /if \(url\.trim\(\) === ""\) \{\s*setTest\(\{ ok: false, text: "Type an address to test\." \}\);\s*return;\s*\}/);
});

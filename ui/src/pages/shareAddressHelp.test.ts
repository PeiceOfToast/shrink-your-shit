// Share address help: the address reads the way the server reads it (the mock mirrors the rule), and the page
// wiring is pinned in source, since the page can't render in a node test.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { readShareAddress } from "../api/mockLibraries.ts";
import { ApiError } from "../api/errors.ts";

test("an address reads as an SMB or an NFS share, in the words the page shows", async () => {
  for (const raw of ["//192.168.1.50/share", "\\\\192.168.1.50\\share", "smb://192.168.1.50/share"]) {
    const a = await readShareAddress(raw);
    assert.equal(a.type, "smb", raw);
    assert.equal(a.display, "an SMB share", raw);
  }
  for (const raw of ["192.168.1.50:/mnt/pool/share", "nfs://192.168.1.50/mnt/pool/share"]) {
    const a = await readShareAddress(raw);
    assert.equal(a.type, "nfs", raw);
    assert.equal(a.display, "an NFS share", raw);
  }
});

test("a folder inside the share reads as the sub path", async () => {
  const a = await readShareAddress("//192.168.1.50/share/sub/deeper");
  assert.equal(a.type, "smb");
  assert.equal(a.sub, "sub/deeper");
});

test("a refused address is invalid_request on raw, with the server's message", async () => {
  for (const raw of ["", "192.168.1.50", "//"]) {
    await assert.rejects(readShareAddress(raw), (e: unknown) => {
      assert.ok(e instanceof ApiError, raw);
      assert.equal(e.code, "invalid_request", raw);
      assert.equal(e.field, "raw", raw);
      assert.ok(e.message.length > 0, raw);
      return true;
    });
  }
});

test("the read waits a short pause after typing, and a stale answer is dropped", () => {
  const help = readFileSync(new URL("./ShareAddressHelp.tsx", import.meta.url), "utf8");
  assert.match(help, /export const READ_AS_DELAY_MS = 300;/);
  assert.match(help, /if \(live\) setRes/);
  assert.match(help, /clearTimeout\(timer\)/);
  assert.match(help, /if \(!value\) \{\s*setRes\(null\)/);
});

test("the help toggle is a button with aria-expanded, and nothing is a hover tooltip", () => {
  const help = readFileSync(new URL("./ShareAddressHelp.tsx", import.meta.url), "utf8");
  assert.match(help, /aria-expanded=\{open\}/);
  assert.match(help, /aria-controls=\{panel\}/);
  assert.doesNotMatch(help, /\btitle=/);
});

test("the help panel lists every form the server accepts, and the share address field shows the example and the read", () => {
  const help = readFileSync(new URL("./ShareAddressHelp.tsx", import.meta.url), "utf8");
  assert.match(help, /192\.168\.1\.50:\/mnt\/pool\/share/);
  assert.match(help, /nfs:\/\/192\.168\.1\.50\/mnt\/pool\/share/);
  assert.match(help, /\/\/192\.168\.1\.50\/share/);
  assert.match(help, /smb:\/\/192\.168\.1\.50\/share/);
  const source = readFileSync(new URL("./LibrarySource.tsx", import.meta.url), "utf8");
  assert.match(source, /<ShareAddressRead raw=\{value\.address\} \/>/);
  assert.match(source, /<ShareAddressHelp \/>/);
  assert.match(source, /Example: \/\/192\.168\.1\.50\/share or 192\.168\.1\.50:\/mnt\/pool\/share/);
});

test("the read calls the server's shares/address path with raw, and the types match the server's answer", () => {
  const real = readFileSync(new URL("../api/real/libraries.ts", import.meta.url), "utf8");
  assert.match(real, /"GET", "\/shares\/address" \+ query\(\{ raw \}\)/);
  const types = readFileSync(new URL("../api/types.ts", import.meta.url), "utf8");
  assert.match(types, /export interface ShareAddress \{\s*type: ShareType;\s*source: string;\s*sub: string;\s*display: string;/);
});

// review2-1130-fef103b: a lone "?" read as a stray character and stretched across the field; and the user's
// //192.168.1.50/SSD (an NFS export) read as SMB with no next step. The button has words and its own width, and the
// read-as line names the other form, by the type the server returned.
test("the help button has words and its own width, and the read-as line names the other form", () => {
  const help = readFileSync(new URL("./ShareAddressHelp.tsx", import.meta.url), "utf8");
  const css = readFileSync(new URL("../styles/panels.css", import.meta.url), "utf8");
  const source = readFileSync(new URL("./LibrarySource.tsx", import.meta.url), "utf8");
  assert.match(help, /className="btn ghost sm share-help-btn"[\s\S]*?>\s*How to write the address\s*<\/button>/);
  assert.match(css, /\.share-help-btn \{\s*align-self: flex-start;/);
  assert.match(help, /`Read as \$\{res\.display\}\. \$\{OTHER_FORM\[res\.type\]\}`/);
  assert.match(help, /smb: "An NFS share\? Write it as server:\/path instead\."/);
  assert.match(help, /nfs: "An SMB \(Windows\) share\? Write it as \/\/server\/share instead\."/);
  assert.match(source, /placeholder="\/\/nas\/videos or nas:\/mnt\/pool\/videos"/);
});

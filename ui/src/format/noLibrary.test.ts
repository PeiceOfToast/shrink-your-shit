import { test } from "node:test";
import assert from "node:assert/strict";
import { NO_LIBRARIES_MESSAGE, SEND_FILES_LINE, dashboardNoLibrary, isNoLibraries, libraryPageHref } from "./noLibrary.ts";

const noLib = { code: "no_libraries", message: NO_LIBRARIES_MESSAGE };
const workers = [
  { id: "office-pc", name: "Office PC", holdingBack: null },
  { id: "den-pc", name: "Den PC", holdingBack: noLib },
];

test("the row reason is the plain sentence the server sends for no library", () => {
  assert.equal(NO_LIBRARIES_MESSAGE, "Not taking work: no libraries yet.");
  assert.equal(isNoLibraries({ holdingBack: noLib }), true);
  assert.equal(isNoLibraries({ holdingBack: { code: "low_disk", message: "Not taking work: 1.2 GB free." } }), false);
  assert.equal(isNoLibraries({ holdingBack: null }), false);
});

test("Add a library goes to that worker's libraries section", () => {
  assert.equal(libraryPageHref("den-pc"), "/workers/den-pc?libraries=1");
});

test("Send files is the one-line explanation the brief asks for", () => {
  assert.equal(SEND_FILES_LINE, "This computer sends each file to the worker and gets the result back; the worker doesn't need your shares.");
});

test("the Dashboard line shows only when files wait and a worker has no library", () => {
  assert.equal(dashboardNoLibrary(0, workers), null);
  assert.equal(dashboardNoLibrary(3, [workers[0]]), null);
  assert.deepEqual(dashboardNoLibrary(3, workers), { name: "Den PC", href: "/workers/den-pc?libraries=1" });
});

// The real path on a real server (contract section 6). Test 1 is the first run: a password only, then the Dashboard. With
// E2E_LIBRARY it also makes a workflow (New workflow, Save and use it), adds the library from Libraries > Add, picks the
// workflow in the library's panel, and scans, so a job can reach Done in test 2. Test 2 converts a clip and checks its Job log; it needs E2E_LIBRARY and E2E_CONVERT=1, so it
// waits until the jobs routes are live (workshop R1-9). Each test runs on the real client (?api=real).
import { expect, test } from "@playwright/test";

// The environment, read without Node's type definitions (the ui tsconfig has none).
const env = (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env ?? {};
const BASE_URL = env.BASE_URL ?? "http://127.0.0.1:8484";
const LIBRARY = env.E2E_LIBRARY;
const PASSWORD = env.E2E_PASSWORD ?? "e2e-password-1";
const CONVERT = env.E2E_CONVERT === "1";

test.describe.configure({ mode: "serial" });
test.setTimeout(11 * 60_000);

test("first run: a password, then the Dashboard; the library is added from Libraries", async ({ page }) => {
  await page.goto(`${BASE_URL}/start?api=real`);
  await page.locator("section[aria-labelledby='st-account']").getByLabel("Password", { exact: true }).fill(PASSWORD);
  await page.getByRole("button", { name: "Finish", exact: true }).click();
  await page.waitForURL((u) => new URL(u).pathname === "/");
  if (LIBRARY) {
    // A workflow, made the way a person makes one: New workflow, a starting point, Start (the editor opens), then Publish.
    await page.goto(`${BASE_URL}/workflows/new?api=real`);
    await page.getByRole("listbox", { name: "Starting points" }).getByRole("option").first().click();
    await page.getByRole("button", { name: "Start", exact: true }).click();
    await page.waitForURL((u) => /\/workflows\/new\/editor/.test(new URL(u).pathname));
    await page.getByRole("button", { name: "Publish", exact: true }).click();
    await page.waitForURL((u) => /^\/workflows\/[^/]+$/.test(new URL(u).pathname));

    // The library: Libraries > Add. Adding it opens the library's panel, where the workflow is picked and saved.
    await page.goto(`${BASE_URL}/libraries?add=1&api=real`);
    const dialog = page.getByRole("dialog", { name: "Add library", exact: true });
    await dialog.getByLabel("Folder", { exact: true }).fill(LIBRARY);
    await dialog.getByLabel("Name", { exact: true }).fill("E2E library");
    await dialog.getByRole("button", { name: "Add library", exact: true }).click();
    await expect(dialog, "the library is added and the dialog closes").toHaveCount(0);
    await page.waitForURL((u) => /^\/libraries\/[^/]+/.test(new URL(u).pathname));
    await page.getByLabel("Workflow", { exact: true }).selectOption({ index: 1 });
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await page.getByRole("button", { name: "Scan now", exact: true }).click();
  }
});

const convert = CONVERT && LIBRARY ? test : test.skip;

convert("a clip converts, and its Job log shows each step", async ({ page }) => {
  // Each Playwright test gets a fresh browser context, so this test signs in itself (test 1's session is not kept).
  await page.goto(`${BASE_URL}/signin?api=real`);
  await page.getByLabel("Password", { exact: true }).fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.waitForURL((u) => new URL(u).pathname !== "/signin");
  // Poll the Done jobs (up to 10 minutes): the rows are tr.row-link, opened by a click.
  const deadline = Date.now() + 10 * 60_000;
  let row = page.locator("tr.row-link").first();
  while (Date.now() < deadline) {
    await page.goto(`${BASE_URL}/jobs?state=done&api=real`);
    // Wait up to 15 s for the list to render: count() reads at once, before the page has loaded, so it never breaks.
    if (await row.waitFor({ state: "visible", timeout: 15_000 }).then(() => true, () => false)) break;
  }
  await expect(row, "a job reached Done within 10 minutes").toHaveCount(1);
  await row.click();
  await page.waitForURL(/\/jobs\/[^/]+/);
  const id = new URL(page.url()).pathname.split("/").filter(Boolean)[1];

  await page.goto(`${BASE_URL}/jobs/${id}/log?api=real`);
  await expect(page.getByText("Not started yet")).toHaveCount(0);
  const steps = page.getByRole("list", { name: "Steps" }).locator("li button");
  await expect(steps.first()).toBeVisible();
  expect(await steps.count()).toBeGreaterThan(0);
  for (const b of await steps.all()) await expect(b).toBeEnabled();
  await expect(page.locator("div.ln").first()).toBeVisible();
});

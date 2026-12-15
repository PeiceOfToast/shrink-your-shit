// Workflow list calls for the mock (page 04 "Data and API"). Rows are an in-memory copy, so a session behaves like the app.
import { emitMockFrame } from "./mockEvents.ts";
import type { WorkflowRow } from "./types.ts";
import { ApiError } from "./errors.ts";
import { getForcedState, isFreshInstall, respond } from "./mockState.ts";
import { WORKFLOW_ROWS } from "./fixtures/workflowRows.ts";
import { currentLibraries } from "./mockLibraries.ts";
import { assertThreeSteps, createDraft, publishedFlowOf, validateFlow } from "./mockFlow.ts";
import type { Flow, WorkflowFile, WorkflowImported } from "./flowTypes.ts";

// The export file: the workflow's own flow, in the format the workshop's API uses. appVersion is the mock's app version (the one its backups report).
const FORMAT = "syp-workflow";
const FORMAT_VERSION = 1;
const APP_VERSION = "0.9.4";
let rows: Omit<WorkflowRow, "usedBy">[] = WORKFLOW_ROWS.map((r) => ({ ...r }));
let seq = 0;

// Used by the picker's Start and by the flow pages' saves: a new draft row, and the state a publish or save sets.
export function createWorkflowRow(input: { name: string; description: string; madeWith: "guided" | "editor" }): string {
  const id = `${input.name.toLowerCase().replace(/[^a-z0-9]+/g, "-") || "workflow"}-${++seq}`;
  rows = [
    ...rows,
    { id, name: input.name, description: input.description, kind: "video", updatedAt: new Date().toISOString(), state: "draft", problemCount: 0, madeWith: input.madeWith, fitsGuided: input.madeWith === "guided" },
  ];
  return id;
}

export function peekWorkflowRow(id: string): Omit<WorkflowRow, "usedBy"> | null {
  return rows.find((r) => r.id === id) ?? null;
}

export function updateWorkflowRow(id: string, patch: Partial<Omit<WorkflowRow, "usedBy" | "id">>): void {
  const cur = find(id);
  rows = rows.map((r) => (r.id === cur.id ? { ...cur, ...patch, updatedAt: new Date().toISOString() } : r));
}

// The libraries that use a workflow, read from the library list at call time.
function usedBy(id: string): WorkflowRow["usedBy"] {
  return currentLibraries()
    .filter((l) => l.workflow?.id === id)
    .map((l) => ({ type: "library" as const, id: l.id, name: l.name }));
}

const withUsage = (r: Omit<WorkflowRow, "usedBy">): WorkflowRow => ({ ...r, usedBy: usedBy(r.id) });

function find(id: string): Omit<WorkflowRow, "usedBy"> {
  const r = rows.find((x) => x.id === id);
  if (!r) throw new ApiError("workflow_not_found", "That workflow doesn't exist.");
  return r;
}

export function listWorkflows(): Promise<WorkflowRow[]> {
  return respond(() => {
    if (getForcedState() === "empty") return [];
    // A fresh install has none of the sample workflows (the real server makes none); what the person makes still shows.
    const fresh = isFreshInstall();
    return rows.filter((r) => !fresh || !WORKFLOW_ROWS.some((w) => w.id === r.id)).map(withUsage);
  });
}

export function duplicateWorkflow(id: string): Promise<WorkflowRow> {
  return respond(() => {
    const src = find(id);
    const copy = { ...src, id: `${id}-copy-${++seq}`, name: `${src.name} copy`, state: "draft" as const, problemCount: 0, fitsGuided: false, updatedAt: new Date().toISOString() };
    rows = [...rows, copy];
    return withUsage(copy);
  });
}

// Refused while a library uses the workflow (the 409 "in_use" of page 04); the page shows the names.
export function deleteWorkflow(id: string): Promise<{ ok: true } | { ok: false; code: "in_use"; usedBy: WorkflowRow["usedBy"] }> {
  return respond(() => {
    find(id);
    const users = usedBy(id);
    if (users.length > 0) return { ok: false as const, code: "in_use" as const, usedBy: users };
    rows = rows.filter((r) => r.id !== id);
    emitMockFrame("workflow.changed", { id });
    return { ok: true as const };
  });
}

// GET /api/v2/workflows/{id}/export: the published revision as a file, named by the workflow's own name and description
// (the server's exportWorkflow). A workflow nobody published has nothing a library runs, so it is refused.
export function exportWorkflow(id: string): Promise<WorkflowFile> {
  return respond(() => {
    const published = publishedFlowOf(id);
    if (!published) throw new ApiError("not_published", "Publish this workflow before exporting it.");
    const row = peekWorkflowRow(id);
    return {
      format: FORMAT,
      formatVersion: FORMAT_VERSION,
      appVersion: APP_VERSION,
      flow: { ...published, name: row?.name ?? published.name, description: row?.description ?? published.description },
    };
  });
}

// POST /api/v2/workflows/import: the file's flow becomes a NEW workflow's draft, never an existing one's. The refusals are
// the server's (workflow_file.go): the old app's file, another format version, a flow that is not the three steps.
// The answer carries the editor's check of the flow, as the server's does.
export async function importWorkflow(text: string): Promise<WorkflowImported> {
  const flow = await respond((): Flow => {
    let data: { format?: unknown; formatVersion?: unknown; flow?: unknown } | null = null;
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
    if (!data || typeof data !== "object" || data.format !== FORMAT || !data.flow || typeof data.flow !== "object") {
      throw new ApiError("not_a_workflow", "This file is from the old app. Make the workflow again here.");
    }
    if (data.formatVersion !== FORMAT_VERSION) {
      throw new ApiError("not_a_workflow", `This file is in format version ${String(data.formatVersion)}. This version of syp opens format version ${FORMAT_VERSION}.`);
    }
    const f = data.flow as Flow;
    try {
      assertThreeSteps(f);
    } catch {
      throw new ApiError("invalid_flow", "A workflow has exactly three steps: Video, Audio and Save.");
    }
    return f;
  });
  const name = flow.name?.trim() ? flow.name : "Imported workflow";
  const made = await createDraft({ name, description: flow.description, flow: { ...flow, name } });
  const check = await validateFlow({ ...flow, name });
  return { id: made.id, problems: check.problems };
}

// Publishing from the editor and the guided page. A new workflow's draft is made once, and its id is handed back before the
// publish, so a refused publish leaves the one draft in place and a retry publishes that same draft.
import type { Flow } from "../api/flowTypes.ts";

export interface PublishApi {
  publishFlow(id: string, flow: Flow): Promise<{ rev: number }>;
}

// Returns the id of the draft that was published, and the revision the publish call answered with (the page holds it).
export async function publishFlowOnce(
  api: PublishApi,
  input: { isNew: boolean; draftId: string; flow: Flow; makeDraft: () => Promise<{ id: string; rev: number }> },
  onCreated: (id: string, rev: number) => void,
): Promise<{ id: string; rev: number }> {
  let id = input.draftId;
  if (input.isNew) {
    const created = await input.makeDraft();
    onCreated(created.id, created.rev);
    id = created.id;
  }
  const published = await api.publishFlow(id, input.flow);
  return { id, rev: published.rev };
}

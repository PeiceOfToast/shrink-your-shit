// What a settings draft becomes when the server's value reloads (a live frame, or a save's own reload). The draft takes
// the new server value only while the person has no unsaved edit: it still equals the value it was taken from. With an
// edit in progress it keeps the edit, so a refetch never overwrites what the person is typing.
export function nextDraft<T>(was: T | undefined, draft: T | undefined, server: T | undefined): T | undefined {
  if (was === undefined || draft === undefined) return server;
  return JSON.stringify(draft) === JSON.stringify(was) ? server : draft;
}

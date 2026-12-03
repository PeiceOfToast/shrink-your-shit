// A form reloaded from the server while the person is editing it: the server's values come in for every field they have
// not changed, and their unsaved changes stay. A field counts as changed when it differs from the last saved form.
// (USER bug 12-03: a scan's live frame reloaded the library panel and put a picked, unsaved folder back.)
export function keepEdits<T extends object>(form: T | null, saved: T | null, server: T): T {
  if (!form || !saved) return server;
  const out = { ...server };
  for (const k of Object.keys(server) as (keyof T)[]) {
    if (form[k] !== saved[k]) out[k] = form[k];
  }
  return out;
}

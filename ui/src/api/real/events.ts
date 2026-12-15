// Real client for the job log and history (GET /jobs/{id}/events, GET /jobs/{id}/history). Typed against the mock, so tsc
// checks the same signatures.
import type * as mock from "../mock.ts";
import { request, type Out } from "../http.ts";

// The job's events. With an attempt number, only that attempt's run events (the server's ?attempt=N); no attempt, or a
// non-positive one, asks for all of them.
export function eventsPath(id: string, attempt?: number): string {
  const base = `/jobs/${encodeURIComponent(id)}/events`;
  return attempt && attempt > 0 ? `${base}?attempt=${attempt}` : base;
}
export const getJobEvents: typeof mock.getJobEvents = (id, attempt) =>
  request<Out<typeof mock.getJobEvents>>("GET", eventsPath(id, attempt));
export const getJobHistory: typeof mock.getJobHistory = (id) =>
  request<Out<typeof mock.getJobHistory>>("GET", `/jobs/${encodeURIComponent(id)}/history`);

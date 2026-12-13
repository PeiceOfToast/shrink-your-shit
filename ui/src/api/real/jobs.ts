// Real client, jobs group (contract section 1): the list, one job, and its neighbours in the list behind the panel.
import type * as mock from "../mock.ts";
import { request, query, type Out } from "../http.ts";

export const getJobs: typeof mock.getJobs = (params = {}) =>
  request<Out<typeof mock.getJobs>>("GET", "/jobs" + query({ ...params }));
export const getJob: typeof mock.getJob = (id) => request<Out<typeof mock.getJob>>("GET", `/jobs/${encodeURIComponent(id)}`);
// GET /jobs/{id}/on-disk: what is at the final path now; asked only when the job page opens the section or "Check again".
export const getOnDisk: typeof mock.getOnDisk = (id) =>
  request<Out<typeof mock.getOnDisk>>("GET", `/jobs/${encodeURIComponent(id)}/on-disk`);
// POST /jobs/actions answers 200 with the ids that changed and the ones it refused, each with its sentence.
export const runJobsAction: typeof mock.runJobsAction = (action, ids) =>
  request<Out<typeof mock.runJobsAction>>("POST", "/jobs/actions", { action, ids });
// POST /jobs/{id}/convert-again answers the same job's detail, now waiting for its new attempt.
export const convertAgain: typeof mock.convertAgain = (id) =>
  request<Out<typeof mock.convertAgain>>("POST", `/jobs/${encodeURIComponent(id)}/convert-again`);
export const getJobNeighbours: typeof mock.getJobNeighbours = (id, state, f = {}) =>
  request<Out<typeof mock.getJobNeighbours>>("GET", `/jobs/${encodeURIComponent(id)}/neighbours` + query({ state, ...f }));

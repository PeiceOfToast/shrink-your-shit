// Real client, workers group (contract section 1): the list, one worker, its own settings (PATCH), the pause, resume and
// all-workers calls, and Add worker (pairing, join requests) and Remove. Testing a worker's folder or the encoders has no
// route yet, so those answer with a plain sentence and send nothing.
import type * as mock from "../mock.ts";
import { request, type Out } from "../http.ts";
import { ApiError } from "../errors.ts";

const notYet = (message: string): Promise<never> => Promise.reject(new ApiError("not_yet", message));

export const getWorkers: typeof mock.getWorkers = () => request<Out<typeof mock.getWorkers>>("GET", "/workers");
export const getWorker: typeof mock.getWorker = (id) =>
  request<Out<typeof mock.getWorker>>("GET", `/workers/${encodeURIComponent(id)}`);
export const patchWorker: typeof mock.patchWorker = (id, patch) =>
  request<Out<typeof mock.patchWorker>>("PATCH", `/workers/${encodeURIComponent(id)}`, patch);

// Pause: finish true lets the file it is on finish first ("Finish them"); false stops it now ("Stop now").
export const pauseWorker: typeof mock.pauseWorker = (id, finish) =>
  request<Out<typeof mock.pauseWorker>>("POST", `/workers/${encodeURIComponent(id)}/pause`, { finish });
export const resumeWorker: typeof mock.resumeWorker = (id) =>
  request<Out<typeof mock.resumeWorker>>("POST", `/workers/${encodeURIComponent(id)}/resume`);
export const removeWorker: typeof mock.removeWorker = (id) =>
  request<void>("DELETE", `/workers/${encodeURIComponent(id)}`);

// Add worker: the code and its command; the wait answers when the other machine asks to join (or 410 when the code ran out);
// Allow answers the new worker's row, Deny answers 204.
export const createPairing: typeof mock.createPairing = () =>
  request<Out<typeof mock.createPairing>>("POST", "/workers/pairings");
export const waitForJoinRequest: typeof mock.waitForJoinRequest = (pairingId) =>
  request<Out<typeof mock.waitForJoinRequest>>("GET", `/workers/pairings/${encodeURIComponent(pairingId)}/join-request`);
export const allowJoinRequest: typeof mock.allowJoinRequest = (requestId) =>
  request<Out<typeof mock.allowJoinRequest>>("POST", `/workers/join-requests/${encodeURIComponent(requestId)}/allow`);
export const denyJoinRequest: typeof mock.denyJoinRequest = (requestId) =>
  request<void>("POST", `/workers/join-requests/${encodeURIComponent(requestId)}/deny`);
export const testWorkerPath: typeof mock.testWorkerPath = () => notYet("Testing a worker's folder isn't connected yet.");
export const waitForPathTest: typeof mock.waitForPathTest = () => notYet("Testing a worker's folder isn't connected yet.");
export const testEncoders: typeof mock.testEncoders = () => notYet("Testing the encoders isn't connected yet.");
export const drainAllWorkers: typeof mock.drainAllWorkers = () =>
  request<Out<typeof mock.drainAllWorkers>>("POST", "/workers/all/drain");
export const startAllWorkers: typeof mock.startAllWorkers = () =>
  request<Out<typeof mock.startAllWorkers>>("POST", "/workers/all/start");

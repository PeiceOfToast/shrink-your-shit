import type { EncoderFamily, JoinRequest } from "../api/types.ts";
import { clockOrDay } from "./time.ts";

const FAMILY: Record<EncoderFamily, string> = { nvenc: "NVIDIA NVENC", qsv: "Intel Quick Sync", vaapi: "VA-API", amf: "AMD AMF", cpu: "Processor" };

// The facts a pending join request shows: what the machine calls itself, its platform, its GPU families and when it asked.
// A request waits until someone answers it, so one from another day names the day: "asked yesterday 14:02".
export function joinRequestFacts(r: JoinRequest, now = Date.now()): { title: string; platform: string; encoders: string; asked: string } {
  return {
    title: r.hostname || r.name,
    platform: `${r.os}/${r.arch}`,
    encoders: r.encoders.length ? r.encoders.map((f) => FAMILY[f]).join(", ") : "No encoders",
    asked: `asked ${clockOrDay(r.requestedAt, now)}`,
  };
}

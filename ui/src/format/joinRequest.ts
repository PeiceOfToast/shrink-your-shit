import type { EncoderFamily, JoinRequest } from "../api/types.ts";
import { clock } from "./time.ts";

const FAMILY: Record<EncoderFamily, string> = { nvenc: "NVIDIA NVENC", qsv: "Intel Quick Sync", vaapi: "VA-API", amf: "AMD AMF", cpu: "Processor" };

// The facts a pending join request shows: what the machine calls itself, its platform, its GPU families and when it asked.
export function joinRequestFacts(r: JoinRequest): { title: string; platform: string; encoders: string; asked: string } {
  return {
    title: r.hostname || r.name,
    platform: `${r.os}/${r.arch}`,
    encoders: r.encoders.length ? r.encoders.map((f) => FAMILY[f]).join(", ") : "No encoders",
    asked: `asked ${clock(r.requestedAt)}`,
  };
}

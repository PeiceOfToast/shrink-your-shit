import type { OnDisk } from "../api/types.ts";
import { sizeText } from "./job.ts";

// What the job's final path holds now, in words (the four matches the server names).
export function onDiskMatchText(m: OnDisk["matches"]): string {
  switch (m) {
    case "result":
      return "The converted file";
    case "original":
      return "The original (put back)";
    case "changed":
      return "A different file than either";
    case "missing":
      return "No file at this path";
  }
}

// "HEVC 1440x720"; "couldn't read the video" when a file is there but has no readable video; "—" when there is no file.
export function onDiskVideoText(o: OnDisk): string {
  if (o.video) return `${o.video.codec.toUpperCase()} ${o.video.width}x${o.video.height}`;
  return o.exists ? "couldn't read the video" : "—";
}

export function onDiskSizeText(o: OnDisk): string {
  return o.sizeBytes != null ? sizeText(o.sizeBytes) : "—";
}

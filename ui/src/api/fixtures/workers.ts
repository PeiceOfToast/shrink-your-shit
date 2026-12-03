import type { WorkerDetail } from "../types.ts";
import { minsAgo } from "./clock.ts";

// The workers the status line counts (one converting, one offline, one idle and holding back). Ids and names match the
// Dashboard's Converting now ("This computer", "NAS box") and the jobs fixtures. The NAS box address is a mock value.
export const WORKERS: WorkerDetail[] = [
  {
    id: "this-computer",
    name: "This computer",
    address: "",
    hostname: "",
    local: true,
    state: "converting",
    since: null,
    slots: 2,
    gpu: { name: "Intel (QSV)", family: "qsv" },
    now: [
      { jobId: "j1", file: "Dune.Part.Two.2024.2160p.REMUX.mkv", step: { index: 3, count: 5, name: "Converting video" } },
      { jobId: "j3", file: "Oppenheimer.2023.2160p.REMUX.mkv", step: null },
    ],
    doneToday: 9,
    pausedGlobally: false, paused: false, finishing: 0,
    test: null,
    holdingBack: null,
    hours: null,
    encoders: [
      {
        family: "qsv", label: "Intel Quick Sync", device: "/dev/dri/renderD128", status: "ok", reason: null,
        codecs: [{ name: "hevc_qsv", ok: true }, { name: "h264_qsv", ok: false }], slots: 2,
      },
      {
        family: "cpu", label: "CPU (x265)", device: null, status: "ok", reason: null,
        codecs: [{ name: "libx265", ok: true }, { name: "libx264", ok: true }, { name: "libsvtav1", ok: true }], slots: 0,
      },
    ],
    libraries: [],
    newLibraries: [],
  },
  {
    // A remote worker with no card: the processor only. It converts one file at a time.
    id: "nas-box",
    name: "NAS box",
    address: "192.168.1.30",
    hostname: "nas-box",
    local: false,
    state: "converting",
    since: null,
    slots: 1,
    gpu: null,
    now: [{ jobId: "j2", file: "The.Bear.S03E04.1080p.WEB-DL.mkv", step: { index: 4, count: 5, name: "Checking the result" } }],
    doneToday: 5,
    pausedGlobally: false, paused: false, finishing: 0,
    test: null,
    holdingBack: null,
    hours: null,
    encoders: [
      {
        family: "cpu", label: "CPU (x265)", device: null, status: "ok", reason: null,
        codecs: [{ name: "libx265", ok: true }, { name: "libx264", ok: true }, { name: "libsvtav1", ok: true }], slots: 1,
      },
    ],
    libraries: [
      { libraryId: "movies", name: "Movies", serverPath: "/media/movies", workerPath: "/volume1/media/movies", mode: "read_write", test: { state: "ok", at: minsAgo(3) } },
      { libraryId: "tv", name: "TV Shows", serverPath: "/media/tv", workerPath: "/volume1/media/tv", mode: "read_write", test: { state: "untested" } },
    ],
    newLibraries: [{ libraryId: "home-videos", name: "Home videos" }],
  },
  {
    // A remote worker whose NVIDIA card fails its test (the reason sentence shows), and whose Intel card works.
    id: "office-pc",
    name: "Office PC",
    address: "192.168.1.41",
    hostname: "office-pc",
    local: false,
    state: "offline",
    since: minsAgo(95),
    slots: 1,
    gpu: { name: "Intel UHD Graphics (QSV)", family: "qsv" },
    now: [],
    doneToday: 0,
    pausedGlobally: false, paused: false, finishing: 0,
    test: null,
    holdingBack: null,
    hours: { from: "09:00", to: "17:00" },
    encoders: [
      {
        family: "nvenc", label: "NVIDIA NVENC", device: "NVIDIA RTX 3060", status: "failing",
        reason: "The NVIDIA driver is too old for this card. Update the driver, then test again.",
        codecs: [{ name: "hevc_nvenc", ok: false }, { name: "h264_nvenc", ok: false }], slots: 0,
      },
      {
        family: "qsv", label: "Intel Quick Sync", device: "/dev/dri/renderD128", status: "ok", reason: null,
        codecs: [{ name: "hevc_qsv", ok: true }, { name: "h264_qsv", ok: true }], slots: 1,
      },
      {
        family: "amf", label: "AMD AMF", device: "AMD Radeon RX 6600", status: "untested", reason: null,
        codecs: [{ name: "hevc_amf", ok: false }], slots: 0,
      },
      {
        family: "cpu", label: "CPU (x265)", device: null, status: "ok", reason: null,
        codecs: [{ name: "libx265", ok: true }, { name: "libx264", ok: true }, { name: "libsvtav1", ok: true }], slots: 0,
      },
    ],
    libraries: [],
    newLibraries: [],
  },
  {
    // A remote worker that is on and idle, but holding back: its disk is nearly full, so it takes no file.
    id: "garage-pc",
    name: "Garage PC",
    address: "192.168.1.44",
    hostname: "garage-pc",
    local: false,
    state: "idle",
    since: minsAgo(20),
    slots: 1,
    gpu: null,
    now: [],
    doneToday: 0,
    pausedGlobally: false, paused: false, finishing: 0,
    test: null,
    holdingBack: { code: "low_disk", message: "Not taking work: 1.2 GB free on /data/work, below the 2.0 GB it keeps free." },
    hours: null,
    encoders: [
      {
        family: "cpu", label: "CPU (x265)", device: null, status: "ok", reason: null,
        codecs: [{ name: "libx265", ok: true }, { name: "libx264", ok: true }], slots: 1,
      },
    ],
    libraries: [],
    newLibraries: [],
  },
];

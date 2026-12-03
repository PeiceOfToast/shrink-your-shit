// Workflow flow calls for the mock (pages 06 and 07): the guide, the answers, the three-step flow, the check,
// the recommended bitrates, saves, publish and the try. A session's edits live in memory, as the app's do.
import { emitMockFrame } from "./mockEvents.ts";
import type { Answers, BitrateLadder, Flow, FlowCheck, FlowProblem, FlowStep, GuideDoc, GuidePreview, StepDefinition, StepId, TryLine, WorkflowDraft, WorkflowLines } from "./flowTypes.ts";
import { STEP_DEFINITIONS } from "./fixtures/stepDefinitions.ts";
import { ApiError } from "./errors.ts";
import { respond } from "./mockState.ts";
import { createWorkflowRow, peekWorkflowRow, updateWorkflowRow } from "./mockWorkflows.ts";
import { languageName } from "../format/language.ts";
import { keepOriginalsDaysNow } from "./mockSettings.ts";

// The answers a new workflow starts from: the guide's defaults. They match internal/api/testdata/contract/guide.json
// (body.defaults); guideDefaults.test.ts fails when they differ.
export const DEFAULT_ANSWERS: Answers = {
  quality: 3,
  slower: false,
  format: "hevc",
  resolution: "keep",
  useGpu: true,
  ifGpuFails: "cpu",
  audio: "stereo_aac",
  allLanguages: true,
  languages: [],
  languagesEverywhere: false,
  subtitles: "keep_all",
  subtitleLanguages: [],
  fileType: "mkv",
  includeDolbyVision: false,
  original: "next_to_original",
  folder: "",
  nameSuffix: "shrunk",
  whenBigger: "keep",
};

// The server's changed_since text (internal/api/workflows.go writeChangedSince), for a save from a stale revision.
const CHANGED_SINCE = "This workflow was saved somewhere else since you opened it. Reload to see the newer version.";
const changedSince = () => new ApiError("changed_since", CHANGED_SINCE);

// Why the guide and the editor grey replacing the original and saving to a chosen folder until item
// 10. The server says the same sentences (internal/flow/answers.go); design's wording is "new file".
const FOLDER_WHY = "Saving to a different folder comes in a later update; for now the new file is saved next to it.";

const FORMAT_LABEL: Record<string, string> = { hevc: "HEVC", h264: "H.264", av1: "AV1" };
const CODEC_LABEL: Record<string, string> ={ aac: "AAC", opus: "Opus", ac3: "AC-3", eac3: "E-AC-3", flac: "FLAC", copy: "Same as the source" };
const CONTAINER_LABEL: Record<string, string> = { mkv: "MKV", mp4: "MP4", webm: "WebM", keep: "Keep the same" };
const CHANNEL_LABEL: Record<string, string> ={ stereo: "stereo", source: "same channels as the source", mono: "mono", "5.1": "5.1" };


const LADDER: BitrateLadder = {
  unit: "Mbps",
  rows: [
    { row: "2160", label: "2160p" },
    { row: "1440", label: "1440p" },
    { row: "1080", label: "1080p" },
    { row: "720", label: "720p" },
    { row: "sd", label: "480p (SD)" },
  ],
  formats: {
    hevc: {
      "2160": { low: 7.8, medium: 12, high: 18 },
      "1440": { low: 3.6, medium: 5.4, high: 7.8 },
      "1080": { low: 1.8, medium: 3.6, high: 5.4 },
      "720": { low: 1.5, medium: 2.4, high: 3.6 },
      sd: { low: 0.6, medium: 0.9, high: 1.5 },
    },
    h264: {
      "2160": { low: 13, medium: 20, high: 30 },
      "1440": { low: 6, medium: 9, high: 13 },
      "1080": { low: 3, medium: 6, high: 9 },
      "720": { low: 2.5, medium: 4, high: 6 },
      sd: { low: 1, medium: 1.5, high: 2.5 },
    },
    av1: {
      "2160": { low: 6.5, medium: 10, high: 15 },
      "1440": { low: 3, medium: 4.5, high: 6.5 },
      "1080": { low: 1.5, medium: 3, high: 4.5 },
      "720": { low: 1.25, medium: 2, high: 3 },
      sd: { low: 0.5, medium: 0.75, high: 1.25 },
    },
  },
  vbrFormats: ["hevc", "h264"],
  // The Quality slider (page 07, rev 4): the processor's CRF at 1080p, and the offsets from the app's own tables.
  slider: [
    { position: 1, name: "Smallest file", crf: 27 },
    { position: 2, name: "Smaller", crf: 25 },
    { position: 3, name: "Balanced", crf: 23 },
    { position: 4, name: "Better quality", crf: 21 },
    { position: 5, name: "Best quality", crf: 19 },
  ],
  crfOffset: { hevc: 0, h264: -5, av1: 9 },
  rowCrfShift: { "2160": 1, "1440": 0, "1080": 0, "720": -1, sd: -1 },
  resolutionRow: { "2160": "2160", "1080": "1080", "720": "720", "480": "sd" },
  cardOffsets: { qsv: { "1": -2, "2": -2, "3": -1, "4": -1, "5": -1 } },
  factors: { fps60: 1.4, hdr: 1.25 },
  vbrMaxFactor: 1.5,
};

// The guide's questions (spec page 06, "Data and API"). Built from the step definitions in the app; here it is the same shape.
const GUIDE: GuideDoc = {
  chips: [
    { id: "shrink_hevc", label: "Shrink to HEVC", always: false, on: { format: "hevc" }, off: { format: "h264" }, available: true },
    { id: "keep_my_languages", label: "Keep only my languages", always: false, on: { allLanguages: false }, off: { allLanguages: true }, available: true },
    { id: "use_gpu", label: "Use the graphics card (QSV)", always: false, on: { useGpu: true }, off: { useGpu: false }, available: true },
    { id: "never_worse", label: "Never make anything worse", always: true, on: {}, off: {}, available: true },
    { id: "hdr_kept", label: "HDR kept, Dolby Vision left alone", always: true, on: {}, off: {}, available: true },
  ],
  parts: [
    {
      id: "video",
      label: "Video",
      fields: [
        {
          key: "format",
          label: "Format",
          type: "choice",
          choices: [
            { value: "hevc", label: "HEVC", available: true },
            { value: "h264", label: "H.264", available: true },
            { value: "av1", label: "AV1", available: true },
          ],
        },
        { key: "quality", label: "Quality", type: "number" },
        { key: "useGpu", label: "Use the graphics card", type: "yesno", more: true },
        {
          key: "ifGpuFails",
          more: true,
          label: "If the graphics card can't do it",
          type: "choice",
          choices: [
            { value: "cpu", label: "Use the processor", available: true },
            { value: "stop", label: "Stop and tell me", available: true },
          ],
        },
        {
          key: "resolution",
          label: "Picture size",
          type: "choice",
          choices: [
            { value: "keep", label: "Same as the source", available: true },
            { value: "1080", label: "1080p", available: true },
            { value: "720", label: "720p", available: true },
            { value: "480", label: "480p", available: true },
          ],
        },
      ],
    },
    {
      id: "audio",
      label: "Audio",
      fields: [
        {
          key: "audio",
          label: "Audio",
          type: "choice",
          choices: [
            { value: "stereo_aac", label: "Stereo AAC", available: true },
            { value: "stereo_aac_surround", label: "AAC, same channels as the source", available: true },
            { value: "eac3_surround", label: "E-AC-3, surround kept", available: true },
            { value: "ac3_surround", label: "AC-3, surround kept", available: true },
            { value: "stereo_opus", label: "Stereo Opus", available: true },
            { value: "as_is", label: "Leave as it is", available: true },
          ],
        },
        { key: "languages", label: "Keep these languages", type: "languages" },
      ],
    },
    {
      id: "subtitles",
      label: "Subtitles",
      fields: [
        {
          key: "subtitles",
          label: "Subtitles",
          type: "choice",
          choices: [
            { value: "keep_all", label: "Keep all", available: true },
            { value: "my_languages", label: "Keep my languages", available: true },
            { value: "text_only", label: "Text only", available: true },
            { value: "srt", label: "Make SRT files", available: true },
          ],
        },
        { key: "subtitleLanguages", label: "Subtitle languages", type: "languages" },
      ],
    },
    {
      id: "file_type",
      label: "File type",
      fields: [
        {
          key: "fileType",
          label: "File type",
          type: "choice",
          choices: [
            { value: "mkv", label: "MKV", available: true },
            { value: "mp4", label: "MP4", available: true },
            { value: "webm", label: "WebM", available: true },
            { value: "keep", label: "Keep the same", available: true },
          ],
        },
      ],
    },
    {
      id: "original",
      label: "The original",
      fields: [
        {
          key: "original",
          label: "Where the new file goes",
          type: "choice",
          choices: [
            { value: "replace", label: "Replace the original", available: true },
            { value: "next_to_original", label: "Next to the original", available: true },
            { value: "one_folder", label: "A different folder", available: false, why: FOLDER_WHY },
            { value: "beside_library", label: "A folder beside the library", available: false, why: FOLDER_WHY },
          ],
        },
        { key: "folder", label: "Folder", type: "folder" },
        {
          key: "whenBigger",
          label: "When the new file is bigger",
          type: "choice",
          choices: [
            { value: "keep", label: "Keep the original", available: true },
            { value: "replace", label: "Replace anyway", available: true },
          ],
        },
      ],
    },
  ],
  defaults: DEFAULT_ANSWERS,
  languages: ["eng", "ger"],
};

// The three fixed steps and their settings, from the answers the preview is built from. The server does this in the app.
const AUDIO_FROM_GUIDED: Record<string, { format: string; channels: string; codec: string | null }> = {
  stereo_aac: { format: "aac", channels: "stereo", codec: null },
  stereo_aac_surround: { format: "aac", channels: "source", codec: null },
  eac3_surround: { format: "aac", channels: "source", codec: "eac3" },
  ac3_surround: { format: "aac", channels: "source", codec: "ac3" },
  stereo_opus: { format: "opus", channels: "stereo", codec: null },
  as_is: { format: "copy", channels: "source", codec: null },
};

// The file types and what each can hold (page 07; dev's selectors.go). MKV and Keep the same take anything.
// The rules are one table: a new rule goes here, not into the editor or the guide.
// The reason names what to pick; WebM gives the video reason first, then the audio one (page 07, the File type field).
const CONTAINER_RULES: Record<string, { why: (video: string, audio: string) => string; ok: (video: string, audio: string) => boolean }> = {
  mkv: { why: () => "", ok: () => true },
  mp4: { why: () => "MP4 can't hold Opus audio.", ok: (_v, audio) => audio !== "opus" },
  webm: {
    why: (video) => (video !== "av1" ? "WebM needs AV1 video. Pick AV1 in Video to use it." : "WebM needs Opus audio. Pick Opus in Audio to use it."),
    ok: (video, audio) => video === "av1" && audio === "opus",
  },
  keep: { why: () => "", ok: () => true },
};

// The audio codec the step will write: Advanced's codec when set, else the Format choice.
function audioCodec(au: Record<string, unknown>): string {
  return String(au.codec || au.format);
}

function step(id: StepId, type: FlowStep["type"], settings: Record<string, unknown>): FlowStep {
  return { id, type, version: 1, settings };
}

export function answersToFlow(a: Answers, meta: { name: string; description: string }): Flow {
  const audio = AUDIO_FROM_GUIDED[String(a.audio ?? "stereo_aac")] ?? AUDIO_FROM_GUIDED.stereo_aac;
  const original = String(a.original ?? "next_to_original");
  const where =
    original === "replace" ? "replace" : original === "one_folder" || original === "beside_library" ? "folder" : "next_to";
  const size = a.resolution && a.resolution !== "keep" ? String(a.resolution) : null;
  return {
    name: meta.name,
    description: meta.description,
    steps: [
      step("video", "video.convert", {
        format: a.format ?? "hevc",
        quality: a.quality ?? 3,
        useGpu: a.useGpu ?? true,
        ifGpuFails: a.ifGpuFails ?? "cpu",
        size,
        width: null,
        height: null,
        rateControl: null,
        bitrateLevel: "medium",
        avgMbps: null,
        maxMbps: null,
        twoPass: false,
        preset: "normal",
        fps: null,
        bitDepth: null,
        hdr: "keep",
        keepDolbyVision: false,
      }),
      step("audio", "audio.tracks", {
        format: audio.format,
        channels: audio.channels,
        allLanguages: a.allLanguages !== false,
        languages: a.allLanguages !== false ? [] : Array.isArray(a.languages) ? a.languages : [],
        codec: audio.codec,
        bitrateKbps: null,
        bitratePer: "channel",
        sampleRate: null,
        downmix: null,
        loudnorm: false,
        commentary: "keep",
        defaultTrack: null,
        keepOriginal: false,
        subtitles: a.subtitles ?? "keep_all",
        subtitleLanguages: Array.isArray(a.subtitleLanguages) ? a.subtitleLanguages : [],
      }),
      step("save", "file.save", {
        where,
        whenBigger: a.whenBigger ?? "keep",
        folder: where === "folder" ? String(a.folder ?? "") : null,
        // The suffix only names a file saved next to its original; in a folder or beside the library it is "".
        nameSuffix: original === "next_to_original" ? (a.nameSuffix ?? "") : "",
        container: a.fileType ?? "mkv",
      }),
    ],
  };
}

// The bitrate the person typed on a video step, in Mb/s: Custom's average only. Every recommended level is the
// ladder, whose number the plan takes from each file's own resolution (raised for HDR and 48 fps+), so it is not
// one number the card can name (#947).
function typedBitrate(s: Record<string, unknown>): number | undefined {
  if (String(s.bitrateLevel ?? "medium") !== "custom" || s.avgMbps == null) return undefined;
  return Number(s.avgMbps);
}

// The closed Video card's bitrate line, in the server's words (internal/flow/steps/video.go videoSummary): the
// typed number when there is one, the rule for every recommended level (#947).
function bitrateSummary(v: Record<string, unknown>): string {
  const label = `${FORMAT_LABEL[String(v.format)]} · ${v.rateControl === "vbr" ? "variable" : "constant"} bitrate`;
  const n = typedBitrate(v);
  if (n != null) return `${label} about ${n} Mb/s`;
  return String(v.bitrateLevel ?? "medium") === "custom" ? label : `${label}, set by each file's resolution`;
}

// The check (page 07 "Data and API"): the problems, the greyed fields and the closed cards' one-liners.
// A flow is exactly the three steps, Video, Audio and Save the result. Returns the steps by id.
export function assertThreeSteps(flow: Flow): Record<StepId, FlowStep> {
  const byId = Object.fromEntries(flow.steps.map((s) => [s.id, s])) as Partial<Record<StepId, FlowStep>>;
  if (flow.steps.length !== 3 || !byId.video || !byId.audio || !byId.save) {
    throw new ApiError("invalid_flow", "A flow has three steps: Video, Audio and Save the result.");
  }
  return byId as Record<StepId, FlowStep>;
}

export function checkFlow(flow: Flow): FlowCheck {
  const byId = assertThreeSteps(flow);
  const v = byId.video.settings;
  const au = byId.audio.settings;
  const sv = byId.save.settings;
  const problems: FlowProblem[] = [];
  const disabled: FlowCheck["disabled"] = [];

  if (v.rateControl === "vbr" && !LADDER.vbrFormats.includes(String(v.format))) {
    problems.push({ stepId: "video", field: "rateControl", code: "vbr_av1", message: "Variable bitrate doesn't work with AV1 yet. Pick Constant bitrate or Quality, or another format." });
  }
  // Ten-bit H.264 is refused (#855, #858): 10 is greyed whenever H.264 is the format, and a stored 10 is also a problem,
  // with the server's sentence (video.bitdepth_h264).
  if (String(v.format) === "h264") {
    const why = "10-bit H.264 plays on few devices, so it isn't offered. Pick HEVC or AV1 for 10-bit.";
    disabled.push({ stepId: "video", field: "bitDepth", value: "10", why });
    if (v.bitDepth === 10) problems.push({ stepId: "video", field: "bitDepth", code: "video.bitdepth_h264", message: why });
  }
  // A chosen folder arrives with a later update: it is greyed with the sentence the server uses, and a stored pick is
  // a problem with its own sentence. Replacing the original is built, so it is not greyed.
  disabled.push({ stepId: "save", field: "where", value: "folder", why: FOLDER_WHY });
  if (sv.where === "folder") {
    problems.push({ stepId: "save", field: "where", code: "save.not_yet", message: FOLDER_WHY });
  }
  if (sv.where === "folder" && !sv.folder) {
    problems.push({ stepId: "save", field: "folder", code: "folder_required", message: "Choose the folder for the new file." });
  }
  if (v.rateControl) {
    disabled.push({ stepId: "video", field: "quality", why: "Not used: Advanced sets a bitrate instead." });
  }
  if (au.codec) {
    disabled.push({ stepId: "audio", field: "format", why: `Advanced is set: ${CODEC_LABEL[String(au.codec)]}. It replaces Format above.` });
  }
  // The file types the video and audio can go into. A pick the table rules out is greyed, and a saved pick that is ruled out is a problem.
  for (const value of Object.keys(CONTAINER_RULES)) {
    const rule = CONTAINER_RULES[value];
    if (rule.ok(String(v.format), audioCodec(au))) continue;
    const why = rule.why(String(v.format), audioCodec(au));
    disabled.push({ stepId: "save", field: "container", value, why });
    if (sv.container === value) {
      problems.push({ stepId: "save", field: "container", code: "container_unsupported", message: `${why} Or pick another file type.` });
    }
  }

  const videoSummary = v.rateControl
    ? bitrateSummary(v)
    : `${FORMAT_LABEL[String(v.format)]} · quality ${v.quality} · graphics card ${v.useGpu ? "automatic" : "off"}`;
  // Flag first, as the server's audio card: Keep every language wins over a list still picked.
  const langs = au.allLanguages !== false ? "every language" : Array.isArray(au.languages) && au.languages.length ? (au.languages as string[]).map(languageName).join(" and ") : "my languages";
  // The subtitles part follows the Subtitles choice; with no subtitle languages picked, they are the audio's.
  const subLangs = Array.isArray(au.subtitleLanguages) && au.subtitleLanguages.length ? (au.subtitleLanguages as string[]).map(languageName).join(" and ") : langs;
  const subPart = au.subtitles === "srt" ? "SRT files"
    : au.subtitles === "text_only" ? "text only"
    : au.subtitles === "my_languages" ? `subtitles: ${subLangs}`
    : "subtitles: keep all";
  const audioSummary = `${CODEC_LABEL[String(au.codec || au.format)]} · ${CHANNEL_LABEL[String(au.channels)]} · ${langs} · ${subPart}`;
  // The file type, then where the result goes. The trash line is only for replacing the original.
  const where = String(sv.where);
  const placed = where === "replace"
    ? "replace the original · old file in the trash 7 days"
    : where === "folder"
      ? `a different folder${sv.folder ? `: ${String(sv.folder)}` : ""}`
      : "next to the original";
  const saveSummary = `${CONTAINER_LABEL[String(sv.container ?? "mkv")] ?? "MKV"} · ${placed}`;

  return { problems, disabled, summaries: { video: videoSummary, audio: audioSummary, save: saveSummary } };
}

// The guide's sentences ("What this does") from the answers. The flow and the check come from the same mapping as the editor.
function sentencesFor(flow: Flow, a: Answers): string[] {
  const v = flow.steps[0].settings;
  const au = flow.steps[1].settings;
  const sv = flow.steps[2].settings;
  const list = (xs: unknown) => (Array.isArray(xs) ? (xs as string[]).map(languageName).join(" and ") : "");
  const sub = list(a.subtitleLanguages) || "every language";
  const subtitles =
    a.subtitles === "srt" ? "Subtitles are made into SRT files."
    : a.subtitles === "text_only" ? "Only text subtitles are kept."
    : a.subtitles === "my_languages" ? `Keeps subtitles in ${sub}.`
    : "Keeps every subtitle.";
  const out = [
    `Converts video to ${FORMAT_LABEL[String(v.format)]} at quality ${v.quality}, ${v.size ? `at most ${String(v.size)}p` : "keeping the picture size"}${v.useGpu ? ", on the graphics card when it can" : ""}.`,
    `Audio: ${CODEC_LABEL[String(au.codec || au.format)]}, ${CHANNEL_LABEL[String(au.channels)]}${list(au.languages) ? `, in ${list(au.languages)}` : au.allLanguages === false ? ", your languages" : ", every language"}.`,
    subtitles,
    a.fileType === "keep" ? "The file keeps its container." : `Saves as ${({ mkv: "MKV", mp4: "MP4", webm: "WebM" } as Record<string, string>)[String(a.fileType)] ?? String(a.fileType)}.`,
  ];
  if (sv.where === "replace") out.push("Replaces the original. The old file goes to the trash and is kept 7 days.");
  else if (sv.where === "folder") out.push(`Puts the new file in ${sv.folder ? String(sv.folder) : "the folder you pick"}; the original stays where it is.`);
  else out.push("Puts the new file next to the original; the original stays where it is.");
  return out;
}

// ---- Documents: one per workflow id, kept in memory for the session.
interface Doc {
  flow: Flow;
  answers: Answers;
  rev: number;
  fitsGuided: boolean;
  // The revision the library runs: set on publish. The panel's three lines describe it, not the draft.
  published?: Flow;
}
const DOCS = new Map<string, Doc>();

// The server's starter, "Shrink videos" (internal/flow/starters.go, as the contract golden workflow.json pins it): the
// answers the guide opens on, and the flow they make, with the contract's keys only.
const STARTER_ANSWERS: Answers = {
  ...DEFAULT_ANSWERS,
  quality: 3,
  format: "hevc",
  useGpu: true,
  ifGpuFails: "cpu",
  audio: "as_is",
  allLanguages: true,
  subtitles: "keep_all",
  resolution: "keep",
  original: "next_to_original",
  fileType: "mkv",
  nameSuffix: "shrunk",
} as Answers;

// The starter's own description (starters.go), kept with the workflow; the library row's text is not the flow's.
const STARTER_DESCRIPTION = "Smaller HEVC files next to the originals.";

function starterFlow(name: string): Flow {
  return {
    name,
    description: STARTER_DESCRIPTION,
    steps: [
      { id: "video", type: "video.convert", version: 1, settings: { format: "hevc", ifGpuFails: "cpu", keepDolbyVision: false, preset: "normal", quality: 3, size: null, useGpu: true } },
      { id: "audio", type: "audio.tracks", version: 1, settings: { allLanguages: true, channels: "source", format: "copy", subtitles: "keep_all" } },
      { id: "save", type: "file.save", version: 1, settings: { container: "mkv", folder: "", nameSuffix: "shrunk", where: "next_to" } },
    ],
  };
}

// The flow the library runs: the revision set on publish. Undefined for a workflow nobody published.
export function publishedFlowOf(id: string): Flow | undefined {
  return docFor(id).published;
}

// The flow of a row: the starter, or for the replace-anyway row a save that replaces the original even when bigger.
function flowOfRow(row: { id: string; name: string }): Flow {
  if (row.id !== "replace-anyway") return starterFlow(row.name);
  const flow = starterFlow(row.name);
  return { ...flow, steps: flow.steps.map((st) => (st.type === "file.save" ? { ...st, settings: { ...st.settings, where: "replace", nameSuffix: "", whenBigger: "replace" } } : st)) };
}

function docFor(id: string): Doc {
  const hit = DOCS.get(id);
  if (hit) return hit;
  const row = peekWorkflowRow(id);
  if (!row) throw new ApiError("workflow_not_found", "That workflow doesn't exist.");
  const doc: Doc = {
    flow: flowOfRow(row),
    answers: { ...STARTER_ANSWERS },
    rev: 1,
    fitsGuided: row.fitsGuided,
    published: row.state === "published" ? flowOfRow(row) : undefined,
  };
  DOCS.set(id, doc);
  return doc;
}

function checkQuality(a: Answers): void {
  const q = Number(a.quality);
  if (!Number.isInteger(q) || q < 1 || q > 5) throw new ApiError("invalid_answer", "Quality is 1 to 5.", "quality");
}

// The cards' settings: the step definitions, a copy of the golden (the server's GET /api/v2/step-definitions).
export function getStepDefinitions(): Promise<StepDefinition[]> {
  return Promise.resolve(STEP_DEFINITIONS);
}

export function getGuide(): Promise<GuideDoc> {
  return respond(() => GUIDE);
}

// Opening a workflow's answers: the saved answers (or the defaults for a new one), whether the guide still fits,
// and the draft's revision the page sends back as baseRev.
export function getGuideAnswers(id: string): Promise<{ answers: Answers; fitsGuided: boolean; rev: number }> {
  return respond(() => {
    if (id === "new") return { answers: { ...DEFAULT_ANSWERS }, fitsGuided: true, rev: 0 };
    const d = docFor(id);
    return { answers: { ...d.answers }, fitsGuided: d.fitsGuided, rev: d.rev };
  });
}

// "What this does": the server turns the answers into the flow and sentences. Nothing is saved.
export function guidePreview(answers: Answers): Promise<GuidePreview> {
  return respond(() => {
    checkQuality(answers);
    const flow = answersToFlow(answers, { name: "", description: "" });
    const check = checkFlow(flow);
    return { sentences: sentencesFor(flow, answers), flow, problems: check.problems, disabled: check.disabled };
  });
}

// Save the answers as a draft: stores them and writes the flow into the draft. The
// caller sends the revision it read as baseRev; a stale one is refused with changed_since.
export function putAnswers(id: string, answers: Answers, baseRev: number): Promise<{ flow: Flow; rev: number }> {
  return respond(() => {
    const d = docFor(id);
    if (baseRev !== d.rev) throw changedSince();
    checkQuality(answers);
    d.answers = { ...answers };
    d.flow = answersToFlow(answers, { name: d.flow.name, description: d.flow.description });
    d.rev += 1;
    d.fitsGuided = true;
    updateWorkflowRow(id, {});
    return { flow: d.flow, rev: d.rev };
  });
}

// The editor's load: the flow and the draft's revision.
export function getFlow(id: string): Promise<WorkflowDraft> {
  return respond(() => {
    const d = docFor(id);
    return { flow: d.flow, rev: d.rev, fitsGuided: d.fitsGuided, summary: linesFor(d.published, keepOriginalsDaysNow()) };
  });
}

// The library panel's three lines for the published revision, with the same sentences and rules as the server's
// steps.WorkflowSentences. No published revision gives three empty lines.
const EMPTY_LINES: WorkflowLines = { converts: "", leavesAlone: "", original: "" };
const SLIDER = ["Smallest file", "Smaller", "Balanced", "Better quality", "Best quality"];
const FOLDER_LATER = "Saving to a different folder comes in a later update; for now the new file is saved next to it.";

export function linesFor(flow: Flow | undefined, keepDays: number): WorkflowLines {
  if (!flow) return EMPTY_LINES;
  const v = flow.steps.find((s) => s.type === "video.convert")?.settings;
  const au = flow.steps.find((s) => s.type === "audio.tracks")?.settings;
  const sv = flow.steps.find((s) => s.type === "file.save")?.settings;
  if (!v || !sv) return EMPTY_LINES;
  const fmt = FORMAT_LABEL[String(v.format)] ?? String(v.format);
  const card = !v.useGpu
    ? "on the processor"
    : v.ifGpuFails === "stop"
      ? "on the graphics card, and it stops if the card can't do the file"
      : "on the graphics card, or the processor if the card can't do the file";
  const parts = [`Converts video to ${fmt} at the ${SLIDER[Number(v.quality) - 1] ?? "Balanced"} setting, ${card}.`];
  if (au) {
    const codec = String(au.codec || au.format || "copy");
    if (codec === "copy") {
      parts.push("Keeps the audio as it is.");
    } else {
      const label = CODEC_LABEL[codec] ?? codec;
      // The server's three sentences (sentences.go): loudness evening converts every track; a channel layout or a sample
      // rate converts a track only when it differs from the track's own; otherwise the plain "except" clause.
      const except = `except tracks already in ${label} and lossy tracks already at or below the target bitrate`;
      const layoutOrRate = au.sampleRate != null || (!!au.channels && au.channels !== "source");
      parts.push(au.loudnorm === true
        ? `Converts audio to ${label}.`
        : layoutOrRate
          ? `Converts audio to ${label}, ${except}; a channel layout or sample rate that differs from a track converts that track.`
          : `Converts audio to ${label}, ${except}.`);
    }
  }
  const leaves = [`Leaves the video alone when it is already in ${fmt}.`];
  if (v.hdr === "skip") leaves.push("Leaves the video in HDR files alone.");
  const where = String(sv.where);
  const original = where === "replace"
    ? (keepDays < 0 ? "" : `The original goes to the trash for ${keepDays === 1 ? "1 day" : `${keepDays} days`}.`)
    : where === "folder"
      ? FOLDER_LATER
      : "The original stays next to the new file.";
  return { converts: parts.join(" "), leavesAlone: leaves.join(" "), original };
}

// Save as a draft from the editor. A draft saved elsewhere since baseRev is refused (dev's changed_since).
export function putDraft(id: string, flow: Flow, baseRev: number): Promise<{ rev: number }> {
  return respond(() => {
    const d = docFor(id);
    if (baseRev !== d.rev) throw changedSince();
    checkFlow(flow);
    d.flow = flow;
    d.fitsGuided = false;
    d.rev += 1;
    updateWorkflowRow(id, { name: flow.name.trim() || peekWorkflowRow(id)!.name, description: flow.description });
    return { rev: d.rev };
  });
}

export function validateFlow(flow: Flow): Promise<FlowCheck> {
  return respond(() => checkFlow(flow));
}

// Publish: refused while the check has an error, so libraries never get a broken flow.
export function publishFlow(id: string, flow: Flow): Promise<{ rev: number; published: true }> {
  return respond(() => {
    const check = checkFlow(flow);
    if (check.problems.length > 0) {
      throw new ApiError("has_problems", `Fix this first: ${check.problems[0].message}`);
    }
    const d = docFor(id);
    d.flow = flow;
    d.published = structuredClone(flow);
    d.fitsGuided = false;
    d.rev += 1;
    updateWorkflowRow(id, { state: "published", problemCount: 0, name: flow.name.trim() || peekWorkflowRow(id)!.name, description: flow.description, fitsGuided: false });
    emitMockFrame("workflow.changed", { id });
    return { rev: d.rev, published: true as const };
  });
}

// The first save of a new workflow (the picker's Start, then Save as a draft): makes the row and returns its id and rev 1.
// Route: POST /api/v2/workflows with {name, description?, answers} (the guide) or {name, description?, flow} (the editor).
// A flow that isn't the three steps is refused with invalid_flow.
export function createDraft(input: { name: string; description?: string; answers?: Answers; flow?: Flow }): Promise<{ id: string; rev: number }> {
  return respond(() => {
    if (input.flow) assertThreeSteps(input.flow);
    const name = input.name.trim() || "New workflow";
    const description = input.description ?? "";
    const id = createWorkflowRow({ name, description, madeWith: input.answers ? "guided" : "editor" });
    const answers = input.answers ?? { ...DEFAULT_ANSWERS };
    const flow = input.flow ?? answersToFlow(answers, { name, description });
    DOCS.set(id, { flow: { ...flow, name, description }, answers, rev: 1, fitsGuided: !!input.answers });
    return { id, rev: 1 };
  });
}

// Try on one file: the mock returns the per-step lines at once (the app runs a preview job and follows its events).
// The real try takes about a minute (a 60 s sample encode); the mock waits a short time so Stop can be seen.
const TRY_MS = 1500;
function waitUnlessStopped(ms: number, signal?: AbortSignal): Promise<void> {
  const stopped = () => new DOMException("The try was stopped.", "AbortError");
  return new Promise((resolve, reject) => {
    if (signal?.aborted) return reject(stopped());
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      clearTimeout(timer);
      reject(stopped());
    };
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

export async function tryFlow(flow: Flow, file: string, signal?: AbortSignal): Promise<{ lines: TryLine[] }> {
  await waitUnlessStopped(TRY_MS, signal);
  return respond(() => {
    checkFlow(flow);
    if (!file.trim()) throw new ApiError("file_required", "Pick a file to try.", "file");
    const v = flow.steps[0].settings;
    const au = flow.steps[1].settings;
    return {
      lines: [
        { stepId: "video", text: `Video: ${FORMAT_LABEL[String(v.format)]} at quality ${v.quality}, about 42% of the original size.` },
        { stepId: "audio", text: `Audio: ${CODEC_LABEL[String(au.codec || au.format)]}, ${CHANNEL_LABEL[String(au.channels)]}.` },
        { stepId: "save", text: "Save: the check that the new file plays passes. Nothing is saved." },
      ],
    };
  });
}

export function getBitrateLadder(): Promise<BitrateLadder> {
  return respond(() => LADDER);
}


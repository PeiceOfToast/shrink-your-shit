import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { getBitrateLadder } from "../api/mockFlow.ts";
import { av1QIndex, boxHeight, cardFamilies, qualityCrf, qualityMeaning } from "./quality.ts";

const ladder = await getBitrateLadder();

// The server's contract golden is what the real client now serves in place of this mock (S2-6).
// Comparing the two means a number changed on either side fails here, not only in the Go table.
test("the served ladder is the numbers the editor was built against", () => {
  const golden = JSON.parse(
    readFileSync(new URL("../../../internal/api/testdata/contract/bitrate-ladder.json", import.meta.url), "utf8"),
  );
  assert.equal(golden.type, "BitrateLadder");
  assert.deepEqual(golden.body, ladder);
});

test("processor CRF at 1080p is the slider number, plus the format offset", () => {
  assert.equal(qualityCrf(ladder, 3, "hevc", null, "1080"), 23);
  assert.equal(qualityCrf(ladder, 3, "h264", null, "1080"), 18);
  assert.equal(qualityCrf(ladder, 3, "av1", null, null), 32);
});

test("720p is one lower, 2160p one higher, from the row shift", () => {
  assert.equal(qualityCrf(ladder, 3, "hevc", null, "720"), 22);
  assert.equal(qualityCrf(ladder, 3, "hevc", null, "2160"), 24);
  assert.equal(qualityCrf(ladder, 3, "hevc", null, "480"), 22);
});

test("HEVC on the Intel card adds the QSV offset for the position", () => {
  assert.equal(qualityCrf(ladder, 1, "hevc", "qsv", "1080"), 25);
  assert.equal(qualityCrf(ladder, 3, "hevc", "qsv", "1080"), 22);
  assert.equal(qualityCrf(ladder, 3, "hevc", "qsv", "2160"), 23);
});

test("HEVC on an NVIDIA card adds that card's offset, not the QSV one", () => {
  const nvidia = { ...ladder, cardOffsets: { nvenc: { "1": -4, "3": -3 } } };
  assert.equal(qualityCrf(nvidia, 3, "hevc", "nvenc", "1080"), 20);
  assert.equal(qualityCrf(nvidia, 1, "hevc", "nvenc", "1080"), 23);
});

test("cardFamilies lists each family the workers have once, in a fixed order, and skips no-card workers", () => {
  assert.deepEqual(cardFamilies([]), []);
  assert.deepEqual(cardFamilies([{ gpu: null }, { gpu: null }]), []);
  assert.deepEqual(cardFamilies([{ gpu: { family: "qsv" } }, { gpu: null }, { gpu: { family: "qsv" } }]), ["qsv"]);
  assert.deepEqual(cardFamilies([{ gpu: { family: "nvenc" } }, { gpu: { family: "qsv" } }]), ["qsv", "nvenc"]);
  assert.deepEqual(cardFamilies([{ gpu: { family: "vaapi" } }, { gpu: { family: "nvenc" } }, { gpu: { family: "qsv" } }]), ["qsv", "nvenc", "vaapi"]);
});

// The server has no AMF card encode: internal/encode/build.go returns ErrRungNotBuilt for the amf family, so an AMD
// card never encodes and its number must not appear in the Quality line.
test("cardFamilies drops AMD (AMF), which the server never encodes on", () => {
  assert.deepEqual(cardFamilies([{ gpu: { family: "amf" } }]), []);
  assert.deepEqual(cardFamilies([{ gpu: { family: "amf" } }, { gpu: { family: "qsv" } }]), ["qsv"]);
});

test("the Quality line names no AMD number for an AMD card, for HEVC or AV1", () => {
  const amd = cardFamilies([{ gpu: { family: "amf" } }]);
  assert.equal(qualityMeaning(ladder, 3, "hevc", amd, null), qualityMeaning(ladder, 3, "hevc", [], null));
  assert.equal(qualityMeaning(ladder, 3, "av1", amd, null), qualityMeaning(ladder, 3, "av1", [], null));
  assert.doesNotMatch(qualityMeaning(ladder, 3, "hevc", cardFamilies([{ gpu: { family: "amf" } }, { gpu: { family: "qsv" } }]), null), /AMD/);
});

test("the Quality line gives one card number per family found", () => {
  const nvidia = { ...ladder, cardOffsets: { ...ladder.cardOffsets, nvenc: { "3": -3 } } };
  const both = qualityMeaning(nvidia, 3, "hevc", ["qsv", "nvenc"], null);
  assert.match(both, /Intel \(QSV\) 22, NVIDIA \(NVENC\) 20\. /);
  assert.match(both, /^The encoder gets 23 at 1080p .*, or its own number on a graphics card: /);
  const qsvOnly = qualityMeaning(nvidia, 3, "hevc", ["qsv"], null);
  assert.match(qsvOnly, /Intel \(QSV\) 22\. /);
  assert.doesNotMatch(qsvOnly, /NVENC/);
});

test("the Quality line names no card when none is used or the format is not HEVC", () => {
  assert.equal(qualityMeaning(ladder, 3, "hevc", [], null),"The encoder gets 23 at 1080p (one lower at 720p and below, one higher at 2160p). For the encoder, a lower number means a better picture and a bigger file.");
  assert.doesNotMatch(qualityMeaning(ladder, 3, "h264", ["qsv"], null), /card/);
  assert.match(qualityMeaning(ladder, 3, "h264", ["qsv"], null), /^The encoder gets 18 /);
});

test("a card family the ladder has no offsets for adds nothing", () => {
  assert.equal(qualityCrf(ladder, 3, "hevc", "vaapi", "1080"), 23);
});

test("no card, or the processor, adds no card offset", () => {
  assert.equal(qualityCrf(ladder, 3, "hevc", null, "1080"), 23);
  assert.equal(qualityCrf(ladder, 3, "h264", null, "1080"), 18);
});

test("the card offset is HEVC only", () => {
  assert.equal(qualityCrf(ladder, 3, "h264", "qsv", "1080"), 18);
  assert.equal(qualityCrf({ ...ladder, cardOffsets: { nvenc: { "3": -3 } } }, 3, "h264", "nvenc", "1080"), 18);
});

// AV1 on a card: the number each encoder is given, as the server's qualityArgs writes it (#1108).
test("AV1 on the Intel card takes HEVC's QSV number at the same position", () => {
  for (const pos of [1, 2, 3, 4, 5]) {
    for (const size of ["720", "1080", "2160"]) {
      assert.equal(qualityCrf(ladder, pos, "av1", "qsv", size), qualityCrf(ladder, pos, "hevc", "qsv", size), `position ${pos} ${size}p`);
    }
  }
  assert.equal(qualityCrf(ladder, 3, "av1", "qsv", "1080"), 22);
});

test("AV1 on VA-API is the 0-255 qindex of the AV1 number", () => {
  assert.equal(qualityCrf(ladder, 3, "av1", "vaapi", "1080"), 128);
  assert.equal(qualityCrf(ladder, 3, "av1", "vaapi", "2160"), 132);
});

test("AV1 on NVIDIA keeps the 0-63 number, with no card offset", () => {
  const nvidia = { ...ladder, cardOffsets: { ...ladder.cardOffsets, nvenc: { "3": -3 } } };
  assert.equal(qualityCrf(nvidia, 3, "av1", "nvenc", "1080"), 32);
});

test("av1QIndex follows libaom's table at the ends", () => {
  assert.equal(av1QIndex(0), 1);
  assert.equal(av1QIndex(1), 4);
  assert.equal(av1QIndex(61), 244);
  assert.equal(av1QIndex(62), 249);
  assert.equal(av1QIndex(63), 255);
  assert.equal(av1QIndex(70), 255);
});

test("the AV1 Quality line gives each card's own number and names the VA-API scale", () => {
  assert.equal(
    qualityMeaning(ladder, 3, "av1", ["qsv", "nvenc", "vaapi"], null),
    "The encoder gets 32 at 1080p (one lower at 720p and below, one higher at 2160p), or its own number on a graphics card: Intel (QSV) 22, NVIDIA (NVENC) 32, VA-API 128 (of 255). For the encoder, a lower number means a better picture and a bigger file.",
  );
  assert.match(qualityMeaning(ladder, 3, "av1", [], null), /^The encoder gets 32 at 1080p/);
});

test("the Quality line has no jargon (no CRF, no processor) and never calls its number a quality, which the slider is (sweep-6014d0d P2-3, review2-1115)", () => {
  for (const format of ["hevc", "h264", "av1"]) {
    for (const families of [[], ["qsv", "nvenc", "vaapi"]] as const) {
      for (const size of [null, "720", "custom"]) {
        const line = qualityMeaning(ladder, 3, format, [...families], size);
        assert.doesNotMatch(line, /CRF|processor|[Qq]uality/, `${format} ${families.join("+")} ${size}`);
      }
    }
  }
});

// A custom box: the server uses the ladder row nearest the height the picture gets inside it (review2-1115-e04913e:
// 1280x720 at position 3 is 22, not the 1080p 23).
test("a custom size uses the row nearest the fitted widescreen height, as the server does", () => {
  assert.equal(boxHeight({ width: 1280, height: 720 }), 720);
  assert.equal(boxHeight({ width: 1280, height: null }), 720);
  assert.equal(boxHeight({ width: null, height: 1600 }), 1600);
  assert.equal(boxHeight({ width: 3840, height: 1000 }), 1000);
  assert.equal(boxHeight({ width: null, height: null }), null);
  const crf = (box: { width: number | null; height: number | null }) => qualityCrf(ladder, 3, "hevc", null, "custom", box);
  assert.equal(crf({ width: 1280, height: 720 }), qualityCrf(ladder, 3, "hevc", null, "720"));
  assert.equal(crf({ width: 3840, height: 2160 }), qualityCrf(ladder, 3, "hevc", null, "2160"));
  assert.equal(crf({ width: 640, height: 360 }), qualityCrf(ladder, 3, "hevc", null, "480"));
  assert.equal(crf({ width: null, height: null }), qualityCrf(ladder, 3, "hevc", null, null));
  assert.match(qualityMeaning(ladder, 3, "hevc", [], "custom", { width: 1280, height: 720 }), /^The encoder gets 22 at the custom size, for a 16:9 picture that fills it \(a smaller picture isn't enlarged, so it gets the number for its size\)\./);
});

// An empty custom box scales nothing: the server uses the source's size, so the line reads as with no size (review2-1115-cef6119).
test("a custom size with an empty box reads like no size at all", () => {
  for (const box of [{ width: null, height: null }, { width: 0, height: 0 }]) {
    assert.equal(qualityMeaning(ladder, 3, "hevc", [], "custom", box), qualityMeaning(ladder, 3, "hevc", [], null));
  }
  assert.equal(qualityMeaning(ladder, 3, "hevc", [], "custom"), qualityMeaning(ladder, 3, "hevc", [], null));
});

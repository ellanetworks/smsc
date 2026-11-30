import { describe, expect, it } from "vitest";
import { segmentText, singleMessage } from "@/utils/sms";

describe("segmentText", () => {
  it.each([
    ["160 septets fit one message", "a".repeat(160), "gsm7", [160]],
    ["161 septets need two", "a".repeat(161), "gsm7", [153, 8]],
    ["extension counts two septets", "a".repeat(159) + "€", "gsm7", [153, 8]],
    [
      "escape pair is not split",
      "a".repeat(152) + "€bbbbbbb",
      "gsm7",
      [152, 9],
    ],
    ["70 UCS-2 characters fit one", "日".repeat(70), "ucs2", [70]],
    ["71 UCS-2 characters need two", "日".repeat(71), "ucs2", [67, 4]],
    [
      "surrogate pair is not split",
      "日".repeat(66) + "😀" + "日".repeat(5),
      "ucs2",
      [66, 7],
    ],
    [
      "one non-GSM character forces UCS-2",
      "a".repeat(100) + "日",
      "ucs2",
      [67, 34],
    ],
    ["empty text is one empty part", "", "gsm7", [0]],
  ])("%s", (_name, text, encoding, partSizes) => {
    expect(segmentText(text)).toEqual({ encoding, partSizes, tooLong: false });
  });

  it("flags text that needs more than 255 parts", () => {
    expect(segmentText("a".repeat(255 * 153)).tooLong).toBe(false);
    expect(segmentText("a".repeat(255 * 153 + 1)).tooLong).toBe(true);
  });

  it("does not treat the escape character as GSM-7", () => {
    expect(segmentText("\x1b").encoding).toBe("ucs2");
  });
});

describe("singleMessage", () => {
  it("counts GSM 7-bit septets against 160", () => {
    expect(singleMessage("a".repeat(160))).toEqual({
      encoding: "gsm7",
      used: 160,
      limit: 160,
      fits: true,
    });
    expect(singleMessage("a".repeat(161)).fits).toBe(false);
  });

  it("counts extension characters as two septets", () => {
    expect(singleMessage("€".repeat(80))).toMatchObject({
      encoding: "gsm7",
      used: 160,
      fits: true,
    });
    expect(singleMessage(`${"€".repeat(80)}a`).fits).toBe(false);
  });

  it("falls back to UCS-2 and counts code units against 70", () => {
    expect(singleMessage("ж".repeat(70))).toEqual({
      encoding: "ucs2",
      used: 70,
      limit: 70,
      fits: true,
    });
    expect(singleMessage("ж".repeat(71)).fits).toBe(false);
    expect(singleMessage("😀".repeat(35)).used).toBe(70);
  });
});

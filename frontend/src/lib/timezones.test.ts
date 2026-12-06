import { describe, expect, it } from "vitest";
import {
  allTimezones,
  browserTimezone,
  isValidTimezone,
  timezoneLabel,
} from "./timezones";

describe("browserTimezone", () => {
  it("returns a valid IANA zone or UTC", () => {
    expect(isValidTimezone(browserTimezone())).toBe(true);
  });
});

describe("allTimezones", () => {
  it("always includes the browser zone, UTC, and the stored zone", () => {
    const zones = allTimezones("America/Chicago");
    expect(zones).toContain(browserTimezone());
    expect(zones).toContain("UTC");
    expect(zones).toContain("America/Chicago");
    expect(new Set(zones).size).toBe(zones.length);
  });

  it("keeps an exotic stored zone selectable", () => {
    expect(allTimezones("Pacific/Kiritimati")).toContain("Pacific/Kiritimati");
  });
});

describe("isValidTimezone", () => {
  it("accepts IANA zones and rejects unknown ones", () => {
    expect(isValidTimezone("Asia/Dhaka")).toBe(true);
    expect(isValidTimezone("Mars/Phobos")).toBe(false);
  });
});

describe("timezoneLabel", () => {
  it("shows the current GMT offset for fixed-offset zones", () => {
    expect(timezoneLabel("Asia/Dhaka")).toContain("GMT+6");
    expect(timezoneLabel("UTC")).toContain("GMT");
  });
});

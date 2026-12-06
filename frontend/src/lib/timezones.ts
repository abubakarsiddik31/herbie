export const ROUTINE_TIMEZONES = [
  "UTC",
  "Asia/Dhaka",
  "America/New_York",
  "America/Los_Angeles",
  "Europe/London",
  "Europe/Berlin",
  "Asia/Tokyo",
  "Asia/Singapore",
  "Asia/Kolkata",
  "Australia/Sydney",
] as const;

/** The browser's IANA timezone ("UTC" when the platform won't say). */
export function browserTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

/** True when tz is a zone Intl (and therefore the browser) understands. */
export function isValidTimezone(timezone: string): boolean {
  try {
    Intl.DateTimeFormat(undefined, { timeZone: timezone });
    return true;
  } catch {
    return false;
  }
}

/**
 * Every IANA zone the browser knows, with the browser zone and UTC pinned
 * first and `extra` (a stored routine timezone) always included so an
 * existing value never renders blank in a controlled select.
 */
export function allTimezones(extra?: string | null): string[] {
  let zones: readonly string[] = ROUTINE_TIMEZONES;
  try {
    const supported = (
      Intl as unknown as { supportedValuesOf?: (key: string) => string[] }
    ).supportedValuesOf?.("timeZone");
    if (Array.isArray(supported) && supported.length > 0) {
      zones = supported;
    }
  } catch {
    zones = ROUTINE_TIMEZONES;
  }
  const merged = [browserTimezone(), "UTC", ...zones];
  const current = extra?.trim();
  if (current) merged.push(current);
  return [...new Set(merged)];
}

/** "GMT+6"-style offset for a zone right now (DST zones shift seasonally). */
export function timezoneOffsetLabel(timezone: string): string {
  try {
    const parts = Intl.DateTimeFormat(undefined, {
      timeZone: timezone,
      timeZoneName: "shortOffset",
    }).formatToParts(new Date());
    return parts.find((p) => p.type === "timeZoneName")?.value ?? "";
  } catch {
    return "";
  }
}

/** "Asia/Dhaka (GMT+6)" — the zone plus its current offset. */
export function timezoneLabel(timezone: string): string {
  const offset = timezoneOffsetLabel(timezone);
  return offset ? `${timezone} (${offset})` : timezone;
}

/** Formats an ISO instant in the given zone, falling back to browser-local. */
export function formatDateTimeInTimezone(iso: string, timezone: string): string {
  const date = new Date(iso);
  try {
    return date.toLocaleString(undefined, { timeZone: timezone });
  } catch {
    return date.toLocaleString();
  }
}

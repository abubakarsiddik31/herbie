import { useMemo } from "react";
import { allTimezones, timezoneLabel } from "@/lib/timezones";
import { cn } from "@/lib/utils";

interface TimezoneSelectProps {
  id?: string;
  "aria-label"?: string;
  value: string;
  onChange: (timezone: string) => void;
  className?: string;
}

/**
 * IANA timezone picker shared by every scheduler (bot routines, workflow
 * schedules, connector digests): the full browser zone list with GMT-offset
 * labels, the current value always included so stored zones never render blank.
 */
export function TimezoneSelect({ id, value, onChange, className, ...rest }: TimezoneSelectProps) {
  const options = useMemo(
    () => allTimezones(value).map((tz) => ({ value: tz, label: timezoneLabel(tz) })),
    [value],
  );
  return (
    <select
      id={id}
      aria-label={rest["aria-label"]}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      className={cn(
        "h-9 w-full rounded-md border border-input bg-transparent px-2.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50",
        className,
      )}
    >
      {options.map((tz) => (
        <option key={tz.value} value={tz.value}>
          {tz.label}
        </option>
      ))}
    </select>
  );
}

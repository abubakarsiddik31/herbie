/** Avatar tint per bot color; keys mirror the backend color whitelist. */
const BOT_AVATAR_CLASS: Record<string, string> = {
  sage: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  sky: "bg-sky-500/10 text-sky-700 dark:text-sky-400",
  amber: "bg-amber-500/10 text-amber-700 dark:text-amber-400",
  rose: "bg-rose-500/10 text-rose-700 dark:text-rose-400",
  violet: "bg-violet-500/10 text-violet-700 dark:text-violet-400",
  slate: "bg-slate-500/10 text-slate-700 dark:text-slate-400",
};

export function avatarClass(color: string) {
  return BOT_AVATAR_CLASS[color] ?? BOT_AVATAR_CLASS.sage;
}

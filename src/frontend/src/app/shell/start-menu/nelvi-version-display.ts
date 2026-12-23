// The menu intentionally shows the release line only. Full build IDs belong
// in Settings > System; never leak the date/counter into the menu label.
export function menuVersionLabel(fullVersion: string): string {
  const match = /^(\d{2})\.(0[1-9]|1[0-2])\.(0|[1-9]\d{0,2})\.\d{6}[1-9]\d*$/.exec(fullVersion.trim());
  if (!match) return '';
  const release = `${match[1]}.${match[2]}`;
  return match[3] === '0' ? release : `${release} R${match[3]}`;
}

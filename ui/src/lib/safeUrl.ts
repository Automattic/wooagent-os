/** Returns the parsed form of an absolute http: or https: address, or null
 *  for anything else. Show and link to the returned value, so the address on
 *  screen is the one the link goes to. */
export function safeHttpUrl(raw: string | undefined): string | null {
  if (!raw) return null;
  try {
    const url = new URL(raw);
    return url.protocol === 'http:' || url.protocol === 'https:'
      ? url.href
      : null;
  } catch {
    return null;
  }
}

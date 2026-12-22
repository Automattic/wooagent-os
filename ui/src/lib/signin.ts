// Sign-in from a one-time link. When the daemon serves the UI, operators
// arrive at `<origin>/#signin=<code>` and the page exchanges the code for the
// session token. The code and the token are never logged.

import { isEmbedded, saveConnection } from '../api/client';

export type SigninResult = 'none' | 'signed_in' | 'failed';

const HASH_PREFIX = '#signin=';
const EXCHANGE_TIMEOUT_MS = 10_000;

/** Exchanges the code in the address, if there is one, and saves the
 *  connection. Never throws, so the app always renders. */
export async function redeemSigninFromLocation(): Promise<SigninResult> {
  // Only a page the daemon served may post the code: its origin is the daemon.
  if (!isEmbedded()) return 'none';
  const { origin, pathname, search, hash } = window.location;
  if (!hash.startsWith(HASH_PREFIX)) return 'none';
  const code = hash.slice(HASH_PREFIX.length);

  try {
    // Strip before the request so a reload or Back never retries the code. The
    // origin is included because a path starting with `//` reads as a host.
    window.history.replaceState(window.history.state, '', origin + pathname + search);
    if (!code) return 'failed';

    // Plain fetch: request() treats a 401 as an expired session.
    const res = await fetch(`${origin}/v1/session`, {
      method: 'POST',
      headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: JSON.stringify({ code }),
      signal: AbortSignal.timeout(EXCHANGE_TIMEOUT_MS),
    });
    if (res.status !== 200) return 'failed';
    const { token } = (await res.json()) as { token?: unknown };
    if (typeof token !== 'string' || !token) return 'failed';
    saveConnection({ daemonUrl: origin, token });
    return 'signed_in';
  } catch {
    return 'failed';
  }
}

/** Reloads when a sign-in link is pasted into a tab that already has the UI
 *  open, which changes only the fragment. The reload then redeems it. */
export function watchSigninHash(
  reload: () => void = () => window.location.reload(),
): void {
  if (!isEmbedded()) return;
  window.addEventListener('hashchange', () => {
    if (window.location.hash.startsWith(HASH_PREFIX)) reload();
  });
}

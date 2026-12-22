import { beforeEach, describe, expect, it, vi } from 'vitest';
import { loadConnection, saveConnection } from '../api/client';
import { redeemSigninFromLocation, watchSigninHash } from './signin';

const origin = window.location.origin;
const saved = { daemonUrl: origin, token: 'old' };

function respond(body: unknown, status = 200) {
  const fetchMock = vi.fn().mockResolvedValue(
    new Response(JSON.stringify(body), {
      status,
      headers: { 'Content-Type': 'application/json' },
    }),
  );
  vi.stubGlobal('fetch', fetchMock);
  return fetchMock;
}

function visit(url: string) {
  window.history.replaceState(null, '', url);
}

beforeEach(() => {
  window.__WOOAGENT_EMBEDDED__ = true;
  visit('/');
});

describe('redeemSigninFromLocation', () => {
  it('redeems the code and strips the fragment', async () => {
    const fetchMock = respond({ token: 'new' });
    const timeout = vi.spyOn(AbortSignal, 'timeout');
    visit('/needs-review#signin=abc');

    await expect(redeemSigninFromLocation()).resolves.toBe('signed_in');

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe(`${origin}/v1/session`);
    expect(init.method).toBe('POST');
    expect(JSON.parse(init.body)).toEqual({ code: 'abc' });
    expect(init.headers).not.toHaveProperty('Authorization');
    expect(timeout).toHaveBeenCalledWith(10_000);
    expect(init.signal).toBe(timeout.mock.results[0].value);
    expect(loadConnection()).toEqual({ daemonUrl: origin, token: 'new' });
    expect(window.location.pathname).toBe('/needs-review');
    expect(window.location.hash).toBe('');
  });

  it('strips the fragment before the request, keeping the path and query', async () => {
    let addressAtRequest = '';
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(async () => {
        addressAtRequest = window.location.href;
        return new Response(JSON.stringify({ token: 'new' }));
      }),
    );
    visit('/done?tab=2#signin=abc');

    await redeemSigninFromLocation();

    expect(addressAtRequest).toBe(`${origin}/done?tab=2`);
  });

  it('redeems the code when the path starts with two slashes', async () => {
    respond({ token: 'new' });
    visit(`${origin}//#signin=abc`);

    await expect(redeemSigninFromLocation()).resolves.toBe('signed_in');

    expect(loadConnection()).toEqual({ daemonUrl: origin, token: 'new' });
    expect(window.location.href).toBe(`${origin}//`);
  });

  it('fails without a request when the fragment cannot be stripped', async () => {
    saveConnection(saved);
    const fetchMock = respond({ token: 'new' });
    visit('/#signin=abc');
    vi.spyOn(window.history, 'replaceState').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError');
    });

    await expect(redeemSigninFromLocation()).resolves.toBe('failed');

    expect(fetchMock).not.toHaveBeenCalled();
    expect(loadConnection()).toEqual(saved);
  });

  it('failed exchange keeps a working session', async () => {
    saveConnection(saved);
    respond({ error: { code: 'signin_invalid', message: 'nope' } }, 401);
    visit('/needs-review#signin=abc');

    await expect(redeemSigninFromLocation()).resolves.toBe('failed');

    expect(loadConnection()).toEqual(saved);
    expect(window.location.hash).toBe('');
  });

  it.each([
    ['a 503', { token: 'new' }, 503],
    ['a 500', { token: 'new' }, 500],
    ['a 201', { token: 'new' }, 201],
    ['a 200 without a token', {}, 200],
    ['an empty token', { token: '' }, 200],
    ['a non-string token', { token: 7 }, 200],
    ['a null body', null, 200],
  ])('reports %s as failed', async (_name, body, status) => {
    saveConnection(saved);
    respond(body, status);
    visit('/#signin=abc');

    await expect(redeemSigninFromLocation()).resolves.toBe('failed');
    expect(loadConnection()).toEqual(saved);
  });

  it.each([
    ['a network error', new TypeError('Failed to fetch')],
    ['a timeout', new DOMException('timed out', 'TimeoutError')],
  ])('reports %s as failed', async (_name, error) => {
    saveConnection(saved);
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(error));
    visit('/#signin=abc');

    await expect(redeemSigninFromLocation()).resolves.toBe('failed');
    expect(loadConnection()).toEqual(saved);
  });

  it('strips an empty code and fails without a request', async () => {
    const fetchMock = respond({ token: 'new' });
    visit('/done#signin=');

    await expect(redeemSigninFromLocation()).resolves.toBe('failed');

    expect(fetchMock).not.toHaveBeenCalled();
    expect(window.location.href).toBe(`${origin}/done`);
  });

  it('does nothing without a sign-in fragment', async () => {
    const fetchMock = respond({ token: 'new' });
    visit('/done#other');

    await expect(redeemSigninFromLocation()).resolves.toBe('none');

    expect(fetchMock).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('#other');
  });

  it('does not send the code when the page is not served by the daemon', async () => {
    delete window.__WOOAGENT_EMBEDDED__;
    const fetchMock = respond({ token: 'new' });
    visit('/#signin=abc');

    await expect(redeemSigninFromLocation()).resolves.toBe('none');

    expect(fetchMock).not.toHaveBeenCalled();
    expect(loadConnection()).toBeNull();
  });
});

describe('watchSigninHash', () => {
  function openInTab(hash: string) {
    visit(`/${hash}`);
    window.dispatchEvent(new HashChangeEvent('hashchange'));
  }

  it('reloads when a sign-in link is pasted into an open tab', () => {
    const reload = vi.fn();
    watchSigninHash(reload);

    openInTab('#other');
    expect(reload).not.toHaveBeenCalled();

    openInTab('#signin=x');
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it('does nothing when the page is not served by the daemon', () => {
    delete window.__WOOAGENT_EMBEDDED__;
    const reload = vi.fn();
    watchSigninHash(reload);

    openInTab('#signin=x');

    expect(reload).not.toHaveBeenCalled();
  });
});

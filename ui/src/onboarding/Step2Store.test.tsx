import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import Step2Store from './Step2Store';
import { api, type Connection, type Store } from '../api/client';

const connection: Connection = { daemonUrl: 'http://daemon.test', token: 'tok' };

const PAIRING_STORE: Store = {
  id: 'store_1',
  url: 'https://shop.test',
  status: 'pairing',
  pairing_code: 'ABCD-1234',
};

function failedStore(failure_reason: string): Store {
  return {
    id: 'store_1',
    url: 'https://shop.test',
    status: 'failed',
    failure_reason,
  };
}

// Expiry is far enough out that a countdown would still be on screen if the
// step stayed in the pairing phase.
function pairingStore(): Store {
  return {
    ...PAIRING_STORE,
    expires_at: new Date(Date.now() + 600_000).toISOString(),
  };
}

// The notice also announces its text in a screen-reader live region; only
// match what's on screen.
const ON_SCREEN = { ignore: '.a11y-speak-region' };

function renderStep() {
  return render(
    <Step2Store connection={connection} onPaired={() => {}} onBack={() => {}} />,
  );
}

async function submitUrl() {
  fireEvent.change(screen.getByLabelText('Store URL'), {
    target: { value: 'https://shop.test' },
  });
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Pair this store' }));
  });
}

function expectRetryableForm(copy: string) {
  expect(screen.getByText(copy, ON_SCREEN)).toBeInTheDocument();
  expect(screen.getByLabelText('Store URL')).toHaveValue('https://shop.test');
  expect(screen.queryByText(/Expires in/)).not.toBeInTheDocument();
  expect(
    screen.getByRole('button', { name: 'Pair this store' }),
  ).toBeEnabled();
}

describe('Step2Store — failed pairing', () => {
  beforeEach(() => {
    vi.spyOn(api.stores, 'list').mockResolvedValue({ stores: [] });
  });

  it.each([
    [
      'pairing_rate_limited',
      'Your store is getting too many pairing requests. Wait a minute, then try again.',
    ],
    [
      'companion_plugin_missing',
      "We couldn't find the Companion Plugin on this store. Install and activate it, then try again.",
    ],
    [
      'operator_rejected',
      "The pairing request was rejected in wp-admin. Try again if that wasn't intended.",
    ],
    [
      'store_refused',
      "Your store didn't accept the pairing request. Check that a security plugin or firewall isn't blocking the WordPress REST API, then try again.",
    ],
    ['something_else', "Pairing didn't finish. Try again."],
  ])('explains %s and keeps the form ready to retry', async (reason, copy) => {
    vi.spyOn(api.stores, 'create').mockResolvedValue(failedStore(reason));

    renderStep();
    await submitUrl();

    expectRetryableForm(copy);
  });

  it('clears the notice when the operator submits again', async () => {
    vi.spyOn(api.stores, 'create')
      .mockResolvedValueOnce(failedStore('operator_rejected'))
      .mockReturnValueOnce(new Promise(() => {}));

    renderStep();
    await submitUrl();
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Pair this store' }));
    });

    expect(screen.queryByText(/was rejected/, ON_SCREEN)).not.toBeInTheDocument();
  });

  it('returns to the form when a poll reports failed', async () => {
    vi.useFakeTimers();
    try {
      vi.spyOn(api.stores, 'create').mockResolvedValue(pairingStore());
      vi.spyOn(api.stores, 'get').mockResolvedValue(
        failedStore('operator_rejected'),
      );

      renderStep();
      await submitUrl();
      expect(screen.getByText(/Expires in/)).toBeInTheDocument();
      await act(() => vi.advanceTimersByTimeAsync(2000));

      expectRetryableForm(
        "The pairing request was rejected in wp-admin. Try again if that wasn't intended.",
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it('fills the URL from the store when a resumed pairing fails', async () => {
    vi.useFakeTimers();
    try {
      vi.spyOn(api.stores, 'list').mockResolvedValue({
        stores: [pairingStore()],
      });
      vi.spyOn(api.stores, 'get').mockResolvedValue(
        failedStore('operator_rejected'),
      );

      await act(async () => {
        renderStep();
      });
      await act(() => vi.advanceTimersByTimeAsync(2000));

      expectRetryableForm(
        "The pairing request was rejected in wp-admin. Try again if that wasn't intended.",
      );
    } finally {
      vi.useRealTimers();
    }
  });
});

// One act per second, so effects run between ticks as they do in a browser.
async function advanceSeconds(seconds: number) {
  for (let i = 0; i < seconds; i++) {
    await act(() => vi.advanceTimersByTimeAsync(1000));
  }
}

function expiringStore(): Store {
  return {
    ...PAIRING_STORE,
    expires_at: new Date(Date.now() + 3000).toISOString(),
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

describe('Step2Store — expired pairing code', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.spyOn(api.stores, 'list').mockResolvedValue({ stores: [] });
    vi.spyOn(api.stores, 'get').mockImplementation(async () => PAIRING_STORE);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('requests one new code while the request is pending', async () => {
    const create = vi
      .spyOn(api.stores, 'create')
      .mockResolvedValueOnce(expiringStore())
      .mockReturnValue(new Promise(() => {}));

    renderStep();
    await submitUrl();
    await advanceSeconds(8);

    // The submit, then a single regenerate.
    expect(create).toHaveBeenCalledTimes(2);
  });

  it('ignores a new code that arrives after pairing failed', async () => {
    const regen = deferred<Store>();
    vi.spyOn(api.stores, 'create')
      .mockResolvedValueOnce(expiringStore())
      .mockReturnValue(regen.promise);

    renderStep();
    await submitUrl();
    await advanceSeconds(4);
    vi.mocked(api.stores.get).mockResolvedValue(
      failedStore('operator_rejected'),
    );
    await advanceSeconds(2);
    await act(async () => regen.resolve(pairingStore()));

    expectRetryableForm(
      "The pairing request was rejected in wp-admin. Try again if that wasn't intended.",
    );
  });

  it('ignores a new code that arrives after the step is closed', async () => {
    const regen = deferred<Store>();
    vi.spyOn(api.stores, 'create')
      .mockResolvedValueOnce(expiringStore())
      .mockReturnValue(regen.promise);
    const onPaired = vi.fn();

    const { unmount } = render(
      <Step2Store
        connection={connection}
        onPaired={onPaired}
        onBack={() => {}}
      />,
    );
    await submitUrl();
    await advanceSeconds(4);
    unmount();
    await act(async () =>
      regen.resolve({ ...PAIRING_STORE, status: 'paired' }),
    );

    expect(onPaired).not.toHaveBeenCalled();
  });

  it('returns to the form when the new code request fails', async () => {
    const create = vi
      .spyOn(api.stores, 'create')
      .mockResolvedValueOnce(expiringStore())
      .mockRejectedValue(new Error('daemon offline'));

    renderStep();
    await submitUrl();
    await advanceSeconds(8);

    expectRetryableForm('daemon offline');
    expect(create).toHaveBeenCalledTimes(2);
  });

  // Resume a pending store, let the code and its one replacement both expire.
  async function timeOutResumedPairing() {
    vi.mocked(api.stores.list).mockResolvedValue({ stores: [expiringStore()] });
    const create = vi
      .spyOn(api.stores, 'create')
      .mockImplementationOnce(async () => expiringStore());

    await act(async () => {
      renderStep();
    });
    await advanceSeconds(10);
    expect(screen.getByText('Pairing took too long')).toBeInTheDocument();
    return create;
  }

  async function clickGetNewCode() {
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Get new code' }));
    });
  }

  it("asks for a new code with the store's URL after a reload", async () => {
    const create = await timeOutResumedPairing();
    create.mockResolvedValue(pairingStore());

    await clickGetNewCode();

    expect(create).toHaveBeenLastCalledWith(connection, 'https://shop.test');
    expect(screen.getByText(/Expires in/)).toBeInTheDocument();
  });

  it('returns to the form when "Get new code" fails after a timeout', async () => {
    const create = await timeOutResumedPairing();
    create.mockRejectedValue(new Error('daemon offline'));

    await clickGetNewCode();

    expectRetryableForm('daemon offline');
  });
});

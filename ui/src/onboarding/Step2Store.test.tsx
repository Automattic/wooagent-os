import { act, fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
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

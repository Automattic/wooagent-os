import { MemoryRouter } from 'react-router-dom';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import App from './App';

vi.mock('./components/AskAgentDrawer', () => ({
  default: () => null,
}));

const STORAGE_KEY = 'wooagent.connection';
const AUTH_NOTICE_FLAG = 'wooagent.authNoticeReason';

function jsonResponse(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    statusText: 'OK',
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('App auth-expired flag detection', () => {
  it('renders the auth expired modal when the persistent 401 flag is present', async () => {
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({ daemonUrl: 'http://daemon.test', token: 'token-123' }),
    );
    sessionStorage.setItem(AUTH_NOTICE_FLAG, 'persistent_401');
    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockResolvedValueOnce(
          jsonResponse({ status: 'ok', version: 'dev', schema_version: '1' }),
        )
        .mockResolvedValueOnce(
          jsonResponse({
            stores: [
              { id: 'store-1', url: 'https://store.test', status: 'paired' },
            ],
          }),
        )
        .mockResolvedValueOnce(
          jsonResponse({
            providers: [
              {
                id: 'provider-1',
                kind: 'anthropic',
                default_model: 'claude',
                is_default: true,
              },
            ],
          }),
        )
        .mockResolvedValueOnce(jsonResponse({ issues: [] }))
        .mockResolvedValueOnce(jsonResponse({ batches: [] })),
    );

    render(
      <MemoryRouter
        initialEntries={['/needs-review']}
        future={{ v7_relativeSplatPath: true, v7_startTransition: true }}
      >
        <App />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(
        screen.getByRole('dialog', { name: 'Session expired' }),
      ).toBeInTheDocument();
    });
  });
});

const SIGN_IN_HEADING = { name: 'Sign in to WooAgent' };

function renderApp(path = '/', signinFailed = false) {
  render(
    <MemoryRouter
      initialEntries={[path]}
      future={{ v7_relativeSplatPath: true, v7_startTransition: true }}
    >
      <App signinFailed={signinFailed} />
    </MemoryRouter>,
  );
}

// A daemon that answers the health check and rejects every token.
function stubDaemonRejectingTokens(message: string) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) =>
    String(input).endsWith('/v1/health')
      ? jsonResponse({ status: 'ok', version: 'dev', schema_version: '1' })
      : new Response(
          JSON.stringify({ error: { code: 'unauthorized', message } }),
          { status: 401 },
        ),
  );
  vi.stubGlobal('fetch', fetchMock);
  return fetchMock;
}

async function chooseToken() {
  fireEvent.click(
    await screen.findByRole('button', { name: 'Use a token instead' }),
  );
  return screen.findByLabelText('Auth token');
}

describe('App sign-in screen', () => {
  it('shows when the daemon served the page and there is no connection', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;

    renderApp('/needs-review');

    expect(
      await screen.findByRole('heading', SIGN_IN_HEADING),
    ).toBeInTheDocument();
    expect(
      screen.queryByText('That sign-in link has expired or was already used.'),
    ).not.toBeInTheDocument();
  });

  it('passes on that the sign-in link failed', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;

    renderApp('/', true);

    await screen.findByRole('heading', SIGN_IN_HEADING);
    expect(
      screen.getAllByText('That sign-in link has expired or was already used.')
        .length,
    ).toBeGreaterThan(0);
  });

  it('leads to the token form, probing the page origin, without a stepper', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;
    const fetchMock = stubDaemonRejectingTokens('unused');

    renderApp('/needs-review');

    expect(await chooseToken()).toBeInTheDocument();
    expect(fetchMock.mock.calls[0][0]).toBe(
      `${window.location.origin}/v1/health`,
    );
    expect(screen.getByText(window.location.origin).parentElement).toHaveTextContent(
      `Found WooAgent OS at ${window.location.origin}. Paste an auth token. To create one, run wooagent auth token create in your terminal.`,
    );
    expect(screen.queryByText('Connect store')).not.toBeInTheDocument();
    expect(screen.queryByRole('heading', SIGN_IN_HEADING)).not.toBeInTheDocument();
  });

  it('leads to the token form from another onboarding step', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;
    stubDaemonRejectingTokens('unused');

    renderApp('/onboard/done');

    expect(await chooseToken()).toBeInTheDocument();
  });

  it('prefills the page origin as the URL when the probe fails', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline')));

    renderApp();
    await chooseToken();

    expect(screen.getByLabelText('WooAgent URL')).toHaveValue(
      window.location.origin,
    );
  });

  it("shows the daemon's message for a token it rejects", async () => {
    window.__WOOAGENT_EMBEDDED__ = true;
    stubDaemonRejectingTokens('Bearer token does not match any active session.');

    renderApp();
    fireEvent.change(await chooseToken(), { target: { value: 'wo_pat_typo' } });
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }));

    await waitFor(() => {
      expect(
        screen.getAllByText('Bearer token does not match any active session.')
          .length,
      ).toBeGreaterThan(0);
    });
    expect(screen.getByLabelText('Auth token')).toHaveValue('wo_pat_typo');
  });

  it('stays out of the way of a working connection when a link fails', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({ daemonUrl: 'http://daemon.test', token: 'token-123' }),
    );
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL) => {
        const path = new URL(String(input)).pathname;
        if (path === '/v1/stores') {
          return jsonResponse({
            stores: [
              { id: 'store-1', url: 'https://store.test', status: 'paired' },
            ],
          });
        }
        if (path === '/v1/model-providers') {
          return jsonResponse({ providers: [{ id: 'provider-1' }] });
        }
        return jsonResponse({ issues: [], batches: [] });
      }),
    );

    renderApp('/needs-review', true);

    expect(
      await screen.findByRole('button', { name: 'Open menu' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('heading', SIGN_IN_HEADING)).not.toBeInTheDocument();
    expect(
      screen.queryByText('That sign-in link has expired or was already used.'),
    ).not.toBeInTheDocument();
  });

  it('leaves onboarding as it is outside the embedded UI', async () => {
    const fetchMock = stubDaemonRejectingTokens('unused');

    renderApp();

    expect(await screen.findByLabelText('Auth token')).toBeInTheDocument();
    expect(fetchMock.mock.calls[0][0]).toBe('http://localhost:7777/v1/health');
    expect(screen.getByText('Connect store')).toBeInTheDocument();
    expect(screen.queryByRole('heading', SIGN_IN_HEADING)).not.toBeInTheDocument();
  });
});

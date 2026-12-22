import { MemoryRouter } from 'react-router-dom';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import App from './App';
import { openBoard } from './lib/navigation';

// jsdom can't load another page.
vi.mock('./lib/navigation', () => ({ openBoard: vi.fn() }));

vi.mock('./components/AskAgentDrawer', () => ({
  default: () => null,
}));

// Records every render of the store and model steps, however brief.
const renderedSteps = vi.hoisted(() => new Set<string>());
vi.mock('./onboarding/Step2Store', async (importOriginal) => {
  const { default: Step } =
    await importOriginal<typeof import('./onboarding/Step2Store')>();
  return {
    default: (props: Parameters<typeof Step>[0]) => {
      renderedSteps.add('store');
      return <Step {...props} />;
    },
  };
});
vi.mock('./onboarding/Step4Model', async (importOriginal) => {
  const { default: Step } =
    await importOriginal<typeof import('./onboarding/Step4Model')>();
  return {
    default: (props: Parameters<typeof Step>[0]) => {
      renderedSteps.add('model');
      return <Step {...props} />;
    },
  };
});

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

function renderApp(path = '/', signinFailed = false, startTransition = true) {
  render(
    <MemoryRouter
      initialEntries={[path]}
      future={{ v7_relativeSplatPath: true, v7_startTransition: startTransition }}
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

const foundSentence = (url: string) =>
  `Found WooAgent OS at ${url}. Paste an auth token. To create one, run wooagent auth token create in your terminal.`;
const MANUAL_SENTENCE =
  'WooAgent OS runs locally on your machine. Paste its URL and an auth token. To create a token, run wooagent auth token create in your terminal.';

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
    expect(screen.getByText(foundSentence(window.location.origin))).toBeInTheDocument();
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

const STORE_STEP =
  'Install the companion plugin and add your store url to get started.';

// A daemon that accepts any token, with as much set up as asked for. Pass
// storesGate to hold back the stores response.
function stubDaemon({
  paired = true,
  provider = true,
  storesGate = Promise.resolve(),
} = {}) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      const path = new URL(String(input)).pathname;
      if (path === '/v1/stores') {
        await storesGate;
        return jsonResponse({
          stores: paired
            ? [{ id: 'store-1', url: 'https://store.test', status: 'paired' }]
            : [],
        });
      }
      if (path === '/v1/model-providers') {
        return jsonResponse({
          providers: provider ? [{ id: 'provider-1' }] : [],
        });
      }
      return jsonResponse({ issues: [], batches: [] });
    }),
  );
}

async function connectWithToken() {
  fireEvent.change(await screen.findByLabelText('Auth token'), {
    target: { value: 'wo_pat_good' },
  });
  fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
}

describe('App after connecting with a token', () => {
  beforeEach(() => renderedSteps.clear());

  // These follow redirects between steps, so the router updates the way it
  // does in main.tsx, outside a transition.
  const renderAsMain = (path = '/') => renderApp(path, false, false);

  it('opens the board when setup is already done', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;
    stubDaemon();

    renderAsMain('/needs-review');
    await chooseToken();
    await connectWithToken();

    expect(
      await screen.findByRole('button', { name: 'Open menu' }),
    ).toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem(STORAGE_KEY)!)).toEqual({
      daemonUrl: window.location.origin,
      token: 'wo_pat_good',
    });
    expect([...renderedSteps]).toEqual([]);
  });

  it.each([
    ['no model provider is set', { provider: false }],
    ['no store is paired', { paired: false }],
  ])('continues setup when %s', async (_name, setup) => {
    window.__WOOAGENT_EMBEDDED__ = true;
    stubDaemon(setup);

    renderAsMain();
    await chooseToken();
    await connectWithToken();

    expect(await screen.findByText(STORE_STEP)).toBeInTheDocument();
    expect(renderedSteps.has('store')).toBe(true);
    expect(
      screen.queryByRole('button', { name: 'Open menu' }),
    ).not.toBeInTheDocument();
  });

  it('opens the board outside the embedded UI too', async () => {
    stubDaemon();

    renderAsMain();
    await connectWithToken();

    expect(
      await screen.findByRole('button', { name: 'Open menu' }),
    ).toBeInTheDocument();
    expect([...renderedSteps]).toEqual([]);
  });

  it('loads the board from the last onboarding step', async () => {
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({ daemonUrl: 'http://daemon.test', token: 'token-123' }),
    );
    stubDaemon({ provider: false });

    renderAsMain('/onboard/done');
    fireEvent.click(
      await screen.findByRole('button', { name: 'Get started' }),
    );

    expect(openBoard).toHaveBeenCalledOnce();
  });

  it('stays on Connecting until the setup check finishes', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;
    let release = () => {};
    stubDaemon({
      storesGate: new Promise<void>((resolve) => {
        release = resolve;
      }),
    });

    renderAsMain();
    await chooseToken();
    await connectWithToken();
    await waitFor(() => {
      expect(localStorage.getItem(STORAGE_KEY)).not.toBeNull();
    });
    // Let anything that doesn't depend on the stores response happen.
    await new Promise((resolve) => setTimeout(resolve, 50));

    expect(screen.getByRole('button', { name: 'Connecting…' })).toBeDisabled();
    expect([...renderedSteps]).toEqual([]);

    release();
    expect(
      await screen.findByRole('button', { name: 'Open menu' }),
    ).toBeInTheDocument();
    expect([...renderedSteps]).toEqual([]);
  });
});

describe('Token form', () => {
  const EMBEDDED = 'Sign in with a token';
  const LOCAL = 'Run WooAgent locally';

  it.each([
    ['in the embedded UI', true, EMBEDDED, LOCAL],
    ['outside the embedded UI', false, LOCAL, EMBEDDED],
  ])('words the detected form %s', async (_name, embedded, heading, other) => {
    window.__WOOAGENT_EMBEDDED__ = embedded;
    stubDaemonRejectingTokens('unused');

    renderApp();
    if (embedded) await chooseToken();
    else await screen.findByLabelText('Auth token');

    const url = embedded ? window.location.origin : 'http://localhost:7777';
    expect(screen.getByText(heading)).toBeInTheDocument();
    expect(screen.queryByText(other)).not.toBeInTheDocument();
    expect(screen.getByText(foundSentence(url))).toBeInTheDocument();
    expect(document.querySelector('code')).toBeNull();
  });

  it.each([
    ['in the embedded UI', true, EMBEDDED, LOCAL],
    ['outside the embedded UI', false, LOCAL, EMBEDDED],
  ])('words the manual form %s', async (_name, embedded, heading, other) => {
    window.__WOOAGENT_EMBEDDED__ = embedded;
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline')));

    renderApp();
    if (embedded) await chooseToken();
    else await screen.findByLabelText('Auth token');

    expect(screen.getByText(heading)).toBeInTheDocument();
    expect(screen.queryByText(other)).not.toBeInTheDocument();
    expect(screen.getByText(MANUAL_SENTENCE)).toBeInTheDocument();
    expect(document.querySelector('code')).toBeNull();
  });

  it('uses the same heading for a saved connection in the embedded UI', async () => {
    window.__WOOAGENT_EMBEDDED__ = true;
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({ daemonUrl: 'http://daemon.test', token: 'token-123' }),
    );
    // The daemon is unreachable while the app loads and back for the form.
    vi.stubGlobal(
      'fetch',
      vi
        .fn(async () => jsonResponse({ status: 'ok' }))
        .mockRejectedValueOnce(new Error('offline')),
    );

    renderApp();
    fireEvent.click(
      await screen.findByRole('button', { name: 'Use a token instead' }),
    );

    expect(
      await screen.findByRole('button', { name: 'Continue' }),
    ).toBeInTheDocument();
    expect(screen.getByText(EMBEDDED)).toBeInTheDocument();
    expect(screen.queryByText(LOCAL)).not.toBeInTheDocument();
  });
});

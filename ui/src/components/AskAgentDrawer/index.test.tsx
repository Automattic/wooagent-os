import { render, screen } from '@testing-library/react';
import type { ComponentType, ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import AskAgentDrawer from './index';
import { askMarkdownComponents } from './markdown';

// @automattic/agenttic-ui can't be loaded in Vitest.
const agenttic = vi.hoisted(() => ({
  Renderer: () => null,
  rendererOptions: [] as Array<{ components?: unknown }>,
  containerRenderers: [] as unknown[],
}));

vi.mock('@automattic/agenttic-ui', () => ({
  createMessageRenderer: (options: { components?: unknown }) => {
    agenttic.rendererOptions.push(options);
    return agenttic.Renderer;
  },
  AgentUIContainer: ({
    children,
    messageRenderer,
  }: {
    children: ReactNode;
    messageRenderer?: ComponentType;
  }) => {
    agenttic.containerRenderers.push(messageRenderer);
    return <div>{children}</div>;
  },
  AgentUIMessages: () => null,
  AgentUIInput: () => null,
}));

describe('AskAgentDrawer message rendering', () => {
  it('renders messages with the chat markdown components', () => {
    render(
      <AskAgentDrawer
        isOpen={false}
        onClose={() => {}}
        connection={{ daemonUrl: 'http://daemon.test', token: 'test-token' }}
      />,
    );

    expect(screen.getByText('Ask agent')).toBeInTheDocument();
    expect(agenttic.rendererOptions).toEqual([
      { components: askMarkdownComponents },
    ]);
    expect(agenttic.containerRenderers.at(-1)).toBe(agenttic.Renderer);
  });
});

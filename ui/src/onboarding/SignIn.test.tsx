import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import SignIn from './SignIn';

const LINK_FAILED = 'That sign-in link has expired or was already used.';

describe('SignIn', () => {
  it('says how to open WooAgent signed in', () => {
    render(<SignIn linkFailed={false} onUseToken={() => {}} />);

    expect(
      screen.getByRole('heading', { name: 'Sign in to WooAgent' }),
    ).toBeInTheDocument();
    expect(
      screen.getByText('Run this in your terminal to open WooAgent signed in:'),
    ).toBeInTheDocument();
    expect(screen.getByText('wooagent open')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Use a token instead' }),
    ).toBeInTheDocument();
    expect(screen.queryByText(LINK_FAILED)).not.toBeInTheDocument();
  });

  it('says when the sign-in link did not work', () => {
    render(<SignIn linkFailed onUseToken={() => {}} />);

    // Notice also announces its text to screen readers, so there can be two.
    expect(screen.getAllByText(LINK_FAILED).length).toBeGreaterThan(0);
  });

  it('reports the choice to use a token', () => {
    const onUseToken = vi.fn();
    render(<SignIn linkFailed={false} onUseToken={onUseToken} />);

    fireEvent.click(screen.getByRole('button', { name: 'Use a token instead' }));

    expect(onUseToken).toHaveBeenCalledTimes(1);
  });
});

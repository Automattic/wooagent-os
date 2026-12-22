import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import SourceRow from './SourceRow';

function renderRow(url: string) {
  return render(
    <SourceRow
      source={{ url, comparable_product: 'Linen napkin set', observed_price: 24 }}
      currency="USD"
      proposed={22}
    />,
  );
}

describe('SourceRow address', () => {
  it('links an https address with its host as the text', () => {
    renderRow('https://www.shop.test/napkins?size=4');

    const link = screen.getByRole('link', { name: 'shop.test' });
    expect(link).toHaveAttribute('href', 'https://www.shop.test/napkins?size=4');
    expect(link.querySelector('svg')).not.toBeNull();
  });

  it.each(['javascript:alert(1)', 'data:text/html,x'])(
    'shows %s as plain text without a link',
    (url) => {
      const { container } = renderRow(url);

      expect(screen.queryByRole('link')).toBeNull();
      expect(screen.getByText(url)).toBeInTheDocument();
      expect(container.querySelectorAll('svg')).toHaveLength(0);
      expect(screen.getByText('Linen napkin set')).toBeInTheDocument();
    },
  );

  it('shows no address row when the address is empty', () => {
    const { container } = renderRow('');

    expect(screen.queryByRole('link')).toBeNull();
    expect(container.querySelectorAll('svg')).toHaveLength(0);
    expect(screen.getByText('Linen napkin set')).toBeInTheDocument();
  });
});

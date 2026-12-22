import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { askMarkdownComponents } from './markdown';

const { a: A, img: Img } = askMarkdownComponents;

const ADDRESS = 'https://y.test/?d=1';

function shownTimes(container: HTMLElement, text: string): number {
  return (container.textContent ?? '').split(text).length - 1;
}

describe('chat images', () => {
  it('shows the alt text and no image', () => {
    const { container } = render(<Img src="https://y.test/c.png" alt="chart" />);

    expect(screen.getByText('chart')).toBeInTheDocument();
    expect(container.querySelector('img')).toBeNull();
  });

  it.each([undefined, ''])('says the image is not shown when alt is %o', (alt) => {
    const { container } = render(<Img src="https://y.test/c.png" alt={alt} />);

    expect(screen.getByText('Image not shown')).toBeInTheDocument();
    expect(container.querySelector('img')).toBeNull();
  });
});

describe('chat links', () => {
  it('opens a new tab and shows the full address beside the label', () => {
    const { container } = render(<A href={ADDRESS}>Your store</A>);

    const link = screen.getByRole('link', { name: /Your store/ });
    expect(link).toHaveAttribute('href', ADDRESS);
    expect(link).toHaveAttribute('target', '_blank');
    expect(link).toHaveAttribute('rel', 'noopener noreferrer');
    expect(screen.getByText(ADDRESS)).toBeVisible();
    expect(shownTimes(container, ADDRESS)).toBe(1);
  });

  function expectIsolatedLeftToRight(element: HTMLElement) {
    expect(element).toHaveAttribute('dir', 'ltr');
    expect(element.style.unicodeBidi).toBe('isolate');
  }

  it('keeps the address after a label left to right', () => {
    render(<A href={ADDRESS}>Your store</A>);

    expectIsolatedLeftToRight(screen.getByText(ADDRESS));
  });

  it.each([undefined, ADDRESS])(
    'keeps the address left to right when the label is %o',
    (label) => {
      render(<A href={ADDRESS}>{label}</A>);

      expectIsolatedLeftToRight(screen.getByRole('link'));
    },
  );

  it('leaves the direction of a written label alone', () => {
    render(<A href={ADDRESS}>Your store</A>);

    expect(screen.getByRole('link')).not.toHaveAttribute('dir');
  });

  it('shows the address once when the label is the address', () => {
    const { container } = render(<A href={ADDRESS}>{ADDRESS}</A>);

    expect(screen.getByRole('link')).toHaveAttribute('href', ADDRESS);
    expect(shownTimes(container, ADDRESS)).toBe(1);
  });

  it('shows the address the link goes to when the label spells it differently', () => {
    const { container } = render(
      <A href="https://y.test/">
        <strong>HTTPS://Y.TEST</strong>
      </A>,
    );

    expect(screen.getByRole('link')).toHaveAttribute('href', 'https://y.test/');
    expect(shownTimes(container, 'https://y.test/')).toBe(1);
    expect(container).not.toHaveTextContent('HTTPS://Y.TEST');
  });

  it('compares the text of nested elements in the label', () => {
    const { container } = render(
      <A href={ADDRESS}>
        https://y.test/<strong>?d=1</strong>
      </A>,
    );

    expect(shownTimes(container, ADDRESS)).toBe(1);
  });

  it('shows the address beside an image label', () => {
    render(
      <A href={ADDRESS}>
        <Img src="https://y.test/c.png" alt="chart" />
      </A>,
    );

    expect(screen.getByRole('link', { name: /chart/ })).toBeInTheDocument();
    expect(screen.getByText(ADDRESS)).toBeInTheDocument();
  });

  it('uses the address as the label when there is none', () => {
    const { container } = render(<A href={ADDRESS} />);

    expect(screen.getByRole('link')).toHaveTextContent(ADDRESS);
    expect(shownTimes(container, ADDRESS)).toBe(1);
  });

  it.each([
    'javascript:alert(1)',
    'data:text/html,x',
    'mailto:other@example.test',
    '/settings',
    '',
    undefined,
  ])('renders only the label when the address is %o', (href) => {
    const { container } = render(<A href={href}>Your store</A>);

    expect(screen.queryByRole('link')).toBeNull();
    expect(container.textContent).toBe('Your store');
  });
});

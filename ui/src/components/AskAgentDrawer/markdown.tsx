// How chat messages render markdown images and links. Kept apart from the
// drawer so it can be tested without @automattic/agenttic-ui.

import {
  isValidElement,
  type ComponentPropsWithoutRef,
  type ReactNode,
} from 'react';
import { Link, Text } from '@wordpress/ui';
import { safeHttpUrl } from '../../lib/safeUrl';

// react-markdown also passes its syntax-tree `node`, which must not reach the
// DOM, so each component picks the props it uses.

function imageText(alt: string | undefined): string {
  return alt?.trim() || 'Image not shown';
}

// CUSTOM: markdown image shown as text. (a) WPDS has no markdown renderer and
// this renders no control. (b) The chat shows the alt text in place of the
// picture. (c) DESIGN.md, AskAgentDrawer.
function ChatImage({ alt }: ComponentPropsWithoutRef<'img'>) {
  return <>{imageText(alt)}</>;
}

function textOf(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(textOf).join('');
  if (!isValidElement<{ alt?: string; children?: ReactNode }>(node)) return '';
  if (node.type === ChatImage) return imageText(node.props.alt);
  return textOf(node.props.children);
}

// An address reads left to right, whatever direction the text around it takes.
const ADDRESS_DIRECTION = { dir: 'ltr', unicodeBidi: 'isolate' } as const;

// CUSTOM: markdown link with its address. (a) WPDS Link draws the link but has
// no variant that also shows where it goes. (b) The full address follows the
// label as secondary text, set left to right and isolated from the label, and
// an address that isn't http or https gets no link. (c) DESIGN.md, AskAgentDrawer.
function ChatLink({ href, children }: ComponentPropsWithoutRef<'a'>) {
  const url = safeHttpUrl(href);
  if (!url) return <>{children}</>;

  const label = textOf(children).trim();
  const labelIsAddress = !label || safeHttpUrl(label) === url;

  return (
    <>
      <Link
        href={url}
        openInNewTab
        rel="noopener noreferrer"
        dir={labelIsAddress ? ADDRESS_DIRECTION.dir : undefined}
        style={{
          overflowWrap: 'anywhere',
          unicodeBidi: labelIsAddress
            ? ADDRESS_DIRECTION.unicodeBidi
            : undefined,
        }}
      >
        {labelIsAddress ? url : children}
      </Link>
      {!labelIsAddress && (
        <>
          {' '}
          <Text
            variant="body-sm"
            dir={ADDRESS_DIRECTION.dir}
            style={{
              unicodeBidi: ADDRESS_DIRECTION.unicodeBidi,
              color: 'var(--wpds-color-foreground-content-neutral-weak)',
              overflowWrap: 'anywhere',
            }}
          >
            {url}
          </Text>
        </>
      )}
    </>
  );
}

export const askMarkdownComponents = { img: ChatImage, a: ChatLink };

import { Card, Notice, Stack, Text } from '@wordpress/ui';
import { Button } from '@wordpress/components';
import wordmarkUrl from '../assets/wooagent-wordmark.png';

interface Props {
  /** True when this page load tried a sign-in link and it did not work. */
  linkFailed: boolean;
  onUseToken(): void;
}

const MUTED = { color: 'var(--wpds-color-foreground-content-neutral-weak)' } as const;

// Shown when the daemon served the page and this browser has no saved
// connection. See DESIGN.md, "Onboarding card".
export default function SignIn({ linkFailed, onUseToken }: Props) {
  return (
    <div className="wa-onboarding-shell">
      <header className="wa-onboarding-header">
        <Stack direction="column" align="center">
          <img
            src={wordmarkUrl}
            alt="WooAgent"
            className="wa-onboarding-wordmark"
          />
        </Stack>
      </header>

      <main className="wa-onboarding-surface">
        <Card.Root>
          <Card.Content>
            <Stack direction="column" gap="lg" align="stretch">
              <Text variant="heading-md" render={<h1 />}>
                Sign in to WooAgent
              </Text>

              {linkFailed && (
                <Notice.Root intent="error">
                  <Notice.Description>
                    That sign-in link has expired or was already used.
                  </Notice.Description>
                </Notice.Root>
              )}

              <Stack direction="column" gap="sm">
                <Text variant="body-sm" style={MUTED}>
                  Run this in your terminal to open WooAgent signed in:
                </Text>
                <Text
                  variant="body-md"
                  style={{ paddingInlineStart: 'var(--wpds-dimension-padding-md)' }}
                >
                  wooagent open
                </Text>
              </Stack>

              <Stack direction="row">
                <Button variant="link" onClick={onUseToken}>
                  Use a token instead
                </Button>
              </Stack>
            </Stack>
          </Card.Content>
        </Card.Root>
      </main>
    </div>
  );
}

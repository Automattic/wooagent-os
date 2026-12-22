package cli

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/mattn/go-isatty"

	"github.com/wooagent-os/wooagent-os/daemon/internal/auth"
)

// daemonURL returns the base URL for reaching a daemon bound to bindAddr from
// the same machine. An empty or wildcard host becomes localhost.
func daemonURL(bindAddr string) (string, error) {
	host, port, err := net.SplitHostPort(bindAddr)
	if err != nil {
		return "", fmt.Errorf("bind address %q: %w", bindAddr, err)
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

// signinURL returns the link that signs a browser in with code. The code sits
// in the fragment, which browsers don't send to the server.
func signinURL(bindAddr, code string) (string, error) {
	base, err := daemonURL(bindAddr)
	if err != nil {
		return "", err
	}
	return base + "/#signin=" + code, nil
}

// writeSigninPage writes <root>/signin.html, readable by the owner only, which
// forwards the browser to url. Opening this file keeps the link off the
// opener's command line.
func writeSigninPage(root, url string) (string, error) {
	path := filepath.Join(root, "signin.html")
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("remove old sign-in page: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create sign-in page: %w", err)
	}
	link := html.EscapeString(url)
	_, err = fmt.Fprintf(f, `<!doctype html>
<meta charset="utf-8">
<meta http-equiv="refresh" content="0;url=%s">
<a href="%s">Open WooAgent</a>
`, link, link)
	if err := errors.Join(err, f.Close()); err != nil {
		return "", fmt.Errorf("write sign-in page: %w", err)
	}
	return path, nil
}

// shouldAutoOpen reports whether a browser opened from this process would
// appear in front of the operator.
func shouldAutoOpen(isTTY bool, goos string, getenv func(string) string) bool {
	if !isTTY || getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" {
		return false
	}
	switch goos {
	case "darwin", "windows":
		return true
	case "linux":
		return getenv("DISPLAY") != "" || getenv("WAYLAND_DISPLAY") != ""
	}
	return false
}

func stdoutIsTTY() bool {
	fd := os.Stdout.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

// openerCommand builds the command that starts a browser.
func openerCommand(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	detach(cmd)
	return cmd
}

// openBrowser opens path with the desktop's default handler. It doesn't wait
// for the handler to exit.
func openBrowser(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = openerCommand("open", path)
	case "linux":
		cmd = openerCommand("xdg-open", path)
	case "windows":
		cmd = openerCommand("rundll32", "url.dll,FileProtocolHandler", path)
	default:
		return fmt.Errorf("opening a browser isn't supported on %s", runtime.GOOS)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // reap the child
	return nil
}

// startSignin creates a sign-in code, prints its link to out and, unless open
// is nil, opens it in a browser. A browser that fails to open isn't an error:
// the printed link still works.
func startSignin(ctx context.Context, am *auth.Manager, root, bindAddr string, open func(path string) error, out io.Writer) error {
	code, err := am.CreateSigninCode(ctx)
	if err != nil {
		return err
	}
	link, err := signinURL(bindAddr, code)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "→ Open WooAgent: %s (works once, expires in 10 minutes)\n", link)
	if open == nil {
		return nil
	}
	path, err := writeSigninPage(root, link)
	if err != nil {
		return err
	}
	if err := open(path); err != nil {
		fmt.Fprintf(out, "→ Couldn't open a browser (%v). Use the link above.\n", err)
	}
	return nil
}

// signinAtStartup is the sign-in step of `wooagent run`. Without a terminal,
// output may be kept in a log, so no code is created and the operator is
// pointed to `wooagent open`.
func signinAtStartup(ctx context.Context, am *auth.Manager, root, bindAddr string, isTTY, noOpen bool, open func(path string) error, out io.Writer) error {
	if !isTTY {
		fmt.Fprintln(out, "→ To sign in, run `wooagent open`.")
		return nil
	}
	if noOpen || !shouldAutoOpen(isTTY, runtime.GOOS, os.Getenv) {
		open = nil
	}
	return startSignin(ctx, am, root, bindAddr, open, out)
}

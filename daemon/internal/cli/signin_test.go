package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/auth"
	"github.com/wooagent-os/wooagent-os/daemon/internal/config"
	"github.com/wooagent-os/wooagent-os/daemon/internal/store"
)

func TestSigninURL(t *testing.T) {
	for _, tc := range []struct{ bind, want string }{
		{"localhost:7777", "http://localhost:7777/#signin=c"},
		{"0.0.0.0:7777", "http://localhost:7777/#signin=c"},
		{"[::]:7777", "http://localhost:7777/#signin=c"},
		{":7777", "http://localhost:7777/#signin=c"},
		{"127.0.0.1:8080", "http://127.0.0.1:8080/#signin=c"},
		{"[::1]:7777", "http://[::1]:7777/#signin=c"},
	} {
		got, err := signinURL(tc.bind, "c")
		if err != nil {
			t.Errorf("signinURL(%q): %v", tc.bind, err)
		} else if got != tc.want {
			t.Errorf("signinURL(%q) = %q, want %q", tc.bind, got, tc.want)
		}
	}
	if _, err := signinURL("localhost", "c"); err == nil {
		t.Error("signinURL without a port: want an error")
	}
}

func TestWriteSigninPage_PrivateAndReplaced(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "signin.html")
	if err := os.WriteFile(old, []byte("old page"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(old, 0o644); err != nil {
		t.Fatal(err)
	}

	path, err := writeSigninPage(root, `http://localhost:7777/#signin=a&b="<`)
	if err != nil {
		t.Fatal(err)
	}
	if path != old {
		t.Errorf("path = %q, want %q", path, old)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	page := string(body)
	const escaped = "http://localhost:7777/#signin=a&amp;b=&#34;&lt;"
	for _, want := range []string{
		`<meta http-equiv="refresh" content="0;url=` + escaped + `">`,
		`<a href="` + escaped + `">Open WooAgent</a>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, "old page") {
		t.Errorf("old content is still there:\n%s", page)
	}
}

func TestShouldAutoOpen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		isTTY bool
		goos  string
		env   map[string]string
		want  bool
	}{
		{"darwin terminal", true, "darwin", nil, true},
		{"windows terminal", true, "windows", nil, true},
		{"linux X11", true, "linux", map[string]string{"DISPLAY": ":0"}, true},
		{"linux Wayland", true, "linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, true},
		{"no terminal", false, "darwin", nil, false},
		{"SSH connection", true, "darwin", map[string]string{"SSH_CONNECTION": "a b"}, false},
		{"SSH tty", true, "linux", map[string]string{"DISPLAY": ":0", "SSH_TTY": "/dev/pts/0"}, false},
		{"linux without a display", true, "linux", nil, false},
		{"unsupported OS", true, "plan9", nil, false},
	} {
		getenv := func(k string) string { return tc.env[k] }
		if got := shouldAutoOpen(tc.isTTY, tc.goos, getenv); got != tc.want {
			t.Errorf("%s: shouldAutoOpen = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func newSigninStore(t *testing.T, dbFile string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), dbFile)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// linkIn returns the sign-in link printed to out.
func linkIn(t *testing.T, out string) string {
	t.Helper()
	const prefix, suffix = "→ Open WooAgent: ", " (works once, expires in 10 minutes)"
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, prefix) && strings.HasSuffix(line, suffix) {
			return strings.TrimSuffix(strings.TrimPrefix(line, prefix), suffix)
		}
	}
	t.Fatalf("no sign-in link in output: %q", out)
	return ""
}

func TestStartSignin_LinkNotPassedToOpener(t *testing.T) {
	root := t.TempDir()
	am := auth.New(newSigninStore(t, filepath.Join(root, "t.db")).DB)
	var opened []string
	var out bytes.Buffer

	err := startSignin(context.Background(), am, root, "localhost:7777", func(path string) error {
		opened = append(opened, path)
		return nil
	}, &out)
	if err != nil {
		t.Fatal(err)
	}

	link := linkIn(t, out.String())
	code := strings.TrimPrefix(link, "http://localhost:7777/#signin=")
	if code == link || code == "" {
		t.Fatalf("unexpected link %q", link)
	}
	if len(opened) != 1 {
		t.Fatalf("opener calls = %d, want 1", len(opened))
	}
	if strings.Contains(opened[0], code) {
		t.Errorf("opener argument %q contains the code", opened[0])
	}
	page, err := os.ReadFile(opened[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), link) {
		t.Errorf("page does not point at the printed link:\n%s", page)
	}
	if err := am.RedeemSigninCode(context.Background(), code); err != nil {
		t.Errorf("printed code does not redeem: %v", err)
	}
}

func TestStartSignin_OpenerFails(t *testing.T) {
	root := t.TempDir()
	am := auth.New(newSigninStore(t, filepath.Join(root, "t.db")).DB)
	var out bytes.Buffer

	err := startSignin(context.Background(), am, root, "localhost:7777",
		func(string) error { return errors.New("no browser") }, &out)
	if err != nil {
		t.Fatalf("startSignin = %v, want nil", err)
	}
	linkIn(t, out.String())
}

func TestStartSignin_PageCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	am := auth.New(newSigninStore(t, filepath.Join(dir, "t.db")).DB)
	var out bytes.Buffer

	err := startSignin(context.Background(), am, filepath.Join(dir, "missing"), "localhost:7777",
		func(string) error {
			t.Error("opener called without a page to open")
			return nil
		}, &out)
	if err != nil {
		t.Fatalf("startSignin = %v, want nil", err)
	}
	linkIn(t, out.String())
	if got := out.String(); !strings.Contains(got, "→ Couldn't open a browser (") ||
		!strings.Contains(got, "). Use the link above.") {
		t.Errorf("output doesn't point back to the link: %q", got)
	}
}

func TestStartSignin_NilOpenerOnlyPrints(t *testing.T) {
	root := t.TempDir()
	am := auth.New(newSigninStore(t, filepath.Join(root, "t.db")).DB)
	var out bytes.Buffer

	if err := startSignin(context.Background(), am, root, "localhost:7777", nil, &out); err != nil {
		t.Fatal(err)
	}
	linkIn(t, out.String())
	if _, err := os.Stat(filepath.Join(root, "signin.html")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("signin.html stat = %v, want not exist", err)
	}
}

func TestSigninAtStartup(t *testing.T) {
	for _, tc := range []struct {
		name          string
		isTTY, noOpen bool
		wantLink      bool
		wantOpens     int
	}{
		{name: "not a terminal", isTTY: false},
		{name: "not a terminal with --no-open", isTTY: false, noOpen: true},
		{name: "terminal with --no-open", isTTY: true, noOpen: true, wantLink: true},
		{name: "terminal that can open a browser", isTTY: true, wantLink: true, wantOpens: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tempHome(t)
			root := t.TempDir()
			st := newSigninStore(t, filepath.Join(root, "t.db"))
			opens := 0
			var out bytes.Buffer

			err := signinAtStartup(context.Background(), auth.New(st.DB), root, "localhost:7777",
				tc.isTTY, tc.noOpen, func(string) error { opens++; return nil }, &out)
			if err != nil {
				t.Fatal(err)
			}

			if opens != tc.wantOpens {
				t.Errorf("opener calls = %d, want %d", opens, tc.wantOpens)
			}
			wantCodes := 0
			if tc.wantLink {
				wantCodes = 1
				linkIn(t, out.String())
			} else if want := "→ To sign in, run `wooagent open`.\n"; out.String() != want {
				t.Errorf("output = %q, want %q", out.String(), want)
			}
			if n := signinCodeCount(t, st); n != wantCodes {
				t.Errorf("sign-in codes = %d, want %d", n, wantCodes)
			}
			_, err = os.Stat(filepath.Join(root, "signin.html"))
			if wrote := err == nil; wrote != (tc.wantOpens > 0) {
				t.Errorf("signin.html written = %v (stat: %v)", wrote, err)
			}
		})
	}
}

// tempHome points HOME at an empty directory and clears the variables that
// decide whether a browser is opened.
func tempHome(t *testing.T) config.Paths {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("DISPLAY", ":0")
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// closedAddr returns a loopback address with nothing listening on it.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// healthServer answers /v1/health with status and returns its address.
func healthServer(t *testing.T, status int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/health" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

func runOpenCmd(bind string, open func(string) error) (string, error) {
	cmd := newOpenCmd(open)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--bind", bind})
	err := cmd.Execute()
	return out.String(), err
}

func signinCodeCount(t *testing.T, st *store.Store) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ui_signin_codes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func mustNotOpen(t *testing.T) func(string) error {
	return func(path string) error {
		t.Errorf("opener called with %q", path)
		return nil
	}
}

func TestOpenCmd_DaemonNotRunning(t *testing.T) {
	for name, addr := range map[string]func(*testing.T) string{
		"nothing listening": closedAddr,
		"health not ok":     func(t *testing.T) string { return healthServer(t, http.StatusNotFound) },
	} {
		t.Run(name, func(t *testing.T) {
			paths := tempHome(t)
			if err := paths.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			st := newSigninStore(t, paths.DBFile)
			bind := addr(t)

			_, err := runOpenCmd(bind, mustNotOpen(t))

			want := "WooAgent isn't running at " + bind + ". Start it with `wooagent run`, or pass --bind if it uses another address."
			if err == nil || err.Error() != want {
				t.Errorf("error = %v, want %q", err, want)
			}
			if n := signinCodeCount(t, st); n != 0 {
				t.Errorf("sign-in codes = %d, want 0", n)
			}
		})
	}
}

func TestOpenCmd_NotRunningNamesTheGivenAddress(t *testing.T) {
	paths := tempHome(t)
	_, port, err := net.SplitHostPort(closedAddr(t))
	if err != nil {
		t.Fatal(err)
	}
	bind := net.JoinHostPort("0.0.0.0", port)

	_, err = runOpenCmd(bind, mustNotOpen(t))

	want := "WooAgent isn't running at " + bind + ". Start it with `wooagent run`, or pass --bind if it uses another address."
	if err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
	if _, statErr := os.Stat(paths.Root); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("state dir stat = %v, want not exist", statErr)
	}
}

func TestOpenCmd_DaemonRunning(t *testing.T) {
	paths := tempHome(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	st := newSigninStore(t, paths.DBFile)
	bind := healthServer(t, http.StatusOK)
	var opened []string

	out, err := runOpenCmd(bind, func(path string) error {
		opened = append(opened, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if link := linkIn(t, out); !strings.HasPrefix(link, "http://"+bind+"/#signin=") {
		t.Errorf("link = %q", link)
	}
	if len(opened) != 1 || opened[0] != filepath.Join(paths.Root, "signin.html") {
		t.Errorf("opened = %v", opened)
	}
	if n := signinCodeCount(t, st); n != 1 {
		t.Errorf("sign-in codes = %d, want 1", n)
	}
}

func TestOpenCmd_OverSSHOnlyPrints(t *testing.T) {
	paths := tempHome(t)
	t.Setenv("SSH_CONNECTION", "a b")
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	newSigninStore(t, paths.DBFile)

	out, err := runOpenCmd(healthServer(t, http.StatusOK), mustNotOpen(t))
	if err != nil {
		t.Fatal(err)
	}
	linkIn(t, out)
}

func TestOpenCmd_NoDatabase(t *testing.T) {
	paths := tempHome(t)

	_, err := runOpenCmd(healthServer(t, http.StatusOK), mustNotOpen(t))

	if err == nil {
		t.Fatal("want an error")
	}
	if _, statErr := os.Stat(paths.Root); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("state dir stat = %v, want not exist", statErr)
	}
}

package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wooagent-os/wooagent-os/daemon/internal/auth"
	"github.com/wooagent-os/wooagent-os/daemon/internal/config"
	"github.com/wooagent-os/wooagent-os/daemon/internal/store"
)

// newOpenCmd builds `wooagent open`. open shows a file in the browser.
func newOpenCmd(open func(path string) error) *cobra.Command {
	var bind string
	c := &cobra.Command{
		Use:   "open",
		Short: "Open the WooAgent UI in a browser, signed in",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			paths, err := config.DefaultPaths()
			if err != nil {
				return err
			}
			cfg, err := config.LoadOrDefault(paths.ConfigFile)
			if err != nil {
				return err
			}
			if bind != "" {
				cfg.BindAddr = bind
			}

			// Checked before the store is opened, so that nothing on disk
			// changes when there's no daemon to sign in to.
			base, err := daemonURL(cfg.BindAddr)
			if err != nil {
				return err
			}
			if !daemonRunning(ctx, base) {
				return fmt.Errorf("WooAgent isn't running at %s. Start it with `wooagent run`, or pass --bind if it uses another address.",
					strings.TrimPrefix(base, "http://"))
			}

			// store.Open would create a missing database, and the running
			// daemon couldn't redeem a code written there.
			if _, err := os.Stat(paths.DBFile); errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("no database at %s — run `wooagent init` first", paths.DBFile)
			} else if err != nil {
				return err
			}
			st, err := store.Open(ctx, paths.DBFile)
			if err != nil {
				return fmt.Errorf("open store: %w", err)
			}
			defer st.Close()

			// Running the command asks for a browser, so only SSH and a
			// missing display hold it back.
			opener := open
			if !shouldAutoOpen(true, runtime.GOOS, os.Getenv) {
				opener = nil
			}
			return startSignin(ctx, auth.New(st.DB), paths.Root, cfg.BindAddr, opener, cmd.OutOrStdout())
		},
	}
	c.Flags().StringVar(&bind, "bind", "", "address the daemon is bound to (default: value of config.bind_addr or localhost:7777)")
	return c
}

// daemonRunning reports whether a daemon answers the health check at base.
func daemonRunning(ctx context.Context, base string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/health", nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

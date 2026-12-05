// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/project-abundance/abundance/internal/api"
)

// cmdAPI implements `abundance api serve --listen 127.0.0.1:PORT [--data-dir DIR]`.
// The token is created on first use in <data-dir>/api-token (mode 0600). The
// command prints the path of that file, never the token itself.
func cmdAPI(ctx context.Context, out, errOut io.Writer, args []string) int {
	if len(args) == 0 || args[0] != "serve" {
		fmt.Fprintln(errOut, "abundance api: usage: abundance api serve --listen 127.0.0.1:PORT [--data-dir DIR]")
		return 2
	}
	fs := flag.NewFlagSet("api serve", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("data-dir", defaultDataDir(), "directory holding this node's index and the API token")
	listen := fs.String("listen", "127.0.0.1:7878", "loopback address to serve on; other addresses are refused")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if err := api.CheckLoopbackAddr(*listen); err != nil {
		return fail(errOut, err)
	}
	p := nodePaths{dir: *dir, index: filepath.Join(*dir, indexName), cas: filepath.Join(*dir, casName)}
	tokenPath := filepath.Join(*dir, api.TokenFileName)
	if err := p.ensureDir(); err != nil {
		return fail(errOut, err)
	}
	token, err := api.LoadOrCreateToken(tokenPath)
	if err != nil {
		return fail(errOut, err)
	}
	_, index, err := p.openStore(ctx)
	if err != nil {
		return fail(errOut, err)
	}
	defer func() { _ = index.Close() }()

	sigCtx, stop := signalContext(ctx)
	defer stop()
	fmt.Fprintf(out, "local API on http://%s (loopback only)\n", *listen)
	fmt.Fprintf(out, "token file %s (send as X-Abundance-Token on POST routes)\n", tokenPath)
	if err := api.Serve(sigCtx, api.Config{Addr: *listen, DataDir: *dir, Index: index, Token: token}); err != nil {
		return fail(errOut, err)
	}
	return 0
}

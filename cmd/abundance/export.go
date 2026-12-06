// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/project-abundance/abundance/internal/export"
	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/site"
)

// cmdExport implements `abundance export <campaign> --format zip [--out PATH]`.
// The bundle is exported to a temporary directory, checked with export.Check,
// and only then zipped, so the zip never holds a bundle that does not verify.
func cmdExport(ctx context.Context, out, errOut io.Writer, args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(errOut, "abundance export: usage: abundance export <campaign> --format zip [--out PATH] [--data-dir DIR]")
		return 2
	}
	campaign := args[0]
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("data-dir", defaultDataDir(), "directory holding this node's key, index and peer list")
	format := fs.String("format", "zip", "bundle format; only zip is supported")
	outPath := fs.String("out", "", "output file (default <campaign>.zip in the current directory)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *format != "zip" {
		return fail(errOut, fmt.Errorf("unsupported --format %q (supported: zip)", *format))
	}
	if campaign == "" || strings.ContainsAny(campaign, `/\`) || campaign == "." || campaign == ".." {
		return fail(errOut, fmt.Errorf("campaign id %q is not a plain identifier", campaign))
	}
	target := *outPath
	if target == "" {
		target = campaign + ".zip"
	}

	p := nodePaths{dir: *dir, key: filepath.Join(*dir, keyFileName), index: filepath.Join(*dir, indexName), cas: filepath.Join(*dir, casName)}
	identity, err := p2p.LoadOrCreateIdentity(p.key)
	if err != nil {
		return fail(errOut, err)
	}
	_, index, err := p.openStore(ctx)
	if err != nil {
		return fail(errOut, err)
	}
	defer func() { _ = index.Close() }()

	tmp, err := os.MkdirTemp("", "abundance-export-")
	if err != nil {
		return fail(errOut, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	m, err := export.Export(ctx, index, tmp, campaign, identity.Ed25519)
	if err != nil {
		return fail(errOut, err)
	}
	if m.EventCount == 0 {
		return fail(errOut, fmt.Errorf("campaign %q has no events in this node's index", campaign))
	}
	if _, err := export.Check(tmp); err != nil {
		return fail(errOut, fmt.Errorf("exported bundle does not verify: %w", err))
	}
	if err := export.ZipDir(tmp, target); err != nil {
		return fail(errOut, err)
	}
	sum, err := fileSHA256(target)
	if err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "exported campaign %s\n", campaign)
	fmt.Fprintf(out, "  events    %d\n", m.EventCount)
	fmt.Fprintf(out, "  artifacts %d\n", m.ArtifactCount)
	fmt.Fprintf(out, "  signed    %t\n", m.Signature != "")
	fmt.Fprintf(out, "  file      %s\n", target)
	fmt.Fprintf(out, "  sha256    %s\n", sum)
	return 0
}

// cmdSite implements `abundance site build --bundle PATH --out DIR`.
func cmdSite(out, errOut io.Writer, args []string) int {
	if len(args) == 0 || args[0] != "build" {
		fmt.Fprintln(errOut, "abundance site: usage: abundance site build --bundle DIR|ZIP --out DIR")
		return 2
	}
	fs := flag.NewFlagSet("site build", flag.ContinueOnError)
	fs.SetOutput(errOut)
	bundle := fs.String("bundle", "", "export bundle directory or zip file (required)")
	dst := fs.String("out", "", "output directory for the static site (required)")
	maxFile := fs.Int64("max-file-bytes", site.DefaultMaxFileBytes, "refuse any artifact or bundle zip larger than this many bytes")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *bundle == "" || *dst == "" {
		return fail(errOut, errors.New("site build needs --bundle and --out"))
	}
	if err := site.BuildWithOptions(*bundle, *dst, site.Options{MaxFileBytes: *maxFile}); err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "static site written to %s (%s, %s, %s, %s, artifacts under %s)\n",
		*dst, site.IndexFile, site.EventsFile, site.ManifestFile, site.ArtifactsIndexFile, site.ArtifactsOutDir)
	return 0
}

func fileSHA256(path string) (string, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open(filepath.Base(path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

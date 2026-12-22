package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"

	"github.com/mistgate/mistgate/internal/buildinfo"
	"github.com/mistgate/mistgate/internal/edgedeploy"
	"github.com/mistgate/mistgate/internal/release"
)

const edgeUsage = `usage:
  mistgate edge deploy --host panel.example.com [--name mistgate-edge] [--d1-location weur] [--bundle DIR | --version vX.Y.Z] [--resume] [--allow-older] [--dry-run] [--insecure-skip-signature]
  mistgate edge deploy --host panel.example.com [--name mistgate-edge] --rollback [--dry-run]
  mistgate edge setup-link --file mistgate-edge-<name>.json
  mistgate edge reset-login --file KEYFILE [--admin LOGIN] [--dry-run]

The Cloudflare API token is read only from CLOUDFLARE_API_TOKEN.
Edge deploy requires Cloudflare Workers Paid and the host's DNS zone on Cloudflare. Reset-login needs Workers Scripts Edit.
On edge, --admin takes an admin login; the VPS mistgate auth reset-login --admin flag takes an admin ID.
`

// releaseVersionRe matches the stamp of a release build (the tag, with or without the v); a development build
// ("0.1.0-dev", a commit hash) does not.
var releaseVersionRe = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(dev|testing)\.[1-9][0-9]*)?$`)

// edgeDefaultVersion is the edge release that goes with this binary, vX.Y.Z; empty for a development build.
func edgeDefaultVersion() string {
	if !releaseVersionRe.MatchString(buildinfo.Version) {
		return ""
	}
	tag := "v" + strings.TrimPrefix(buildinfo.Version, "v")
	if !release.ValidChannelTag(tag) {
		return ""
	}
	return tag
}

func runEdge(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(edgeUsage)
	}
	switch args[0] {
	case "-h", "-help", "--help", "help":
		fmt.Fprint(out, edgeUsage)
		return nil
	case "deploy":
		return runEdgeDeploy(args[1:], out)
	case "setup-link":
		return runEdgeSetupLink(args[1:], out)
	case "reset-login":
		return runEdgeResetLogin(args[1:], out)
	default:
		return errors.New(edgeUsage)
	}
}

func runEdgeDeploy(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("mistgate edge deploy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	host := fs.String("host", "", "public panel hostname, without scheme or path")
	name := fs.String("name", "mistgate-edge", "base name of the Workers: the front Worker has it, the others are <name>-link, -public, -admin, -jobs and -provision; also the name of the D1 database")
	d1Location := fs.String("d1-location", "weur", "Cloudflare D1 location")
	bundleDir := fs.String("bundle", "", "local edge release directory")
	version := fs.String("version", "", "edge release tag, vX.Y.Z (default: this binary's own release)")
	resume := fs.Bool("resume", false, "resume using the local deployment file")
	allowOlder := fs.Bool("allow-older", false, "deploy a release older than the one deployed before")
	dryRun := fs.Bool("dry-run", false, "print the plan and make GET requests only")
	rollback := fs.Bool("rollback", false, "put every Worker back on the version it had before the last deploy (the D1 database is not rolled back)")
	skipSignature := fs.Bool("insecure-skip-signature", false, "skip signature verification for a local development bundle")
	if err := fs.Parse(args); err != nil {
		return edgeParseError(err, out)
	}
	if fs.NArg() != 0 || *host == "" {
		return errors.New(edgeUsage)
	}
	if *skipSignature && *bundleDir == "" {
		return errors.New("--insecure-skip-signature is only available with --bundle DIR")
	}
	if *skipSignature {
		fmt.Fprintln(out, "WARNING: signature verification is disabled for this local development bundle.")
	}
	pub, keyErr := buildinfo.ReleasePublicKey()
	if keyErr != nil && !*skipSignature && !errors.Is(keyErr, buildinfo.ErrUnsignedBuild) {
		return fmt.Errorf("compiled release key: %w", keyErr)
	}
	// No overall timeout covers the uploads; Ctrl+C is the way out.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return edgedeploy.Deploy(ctx, edgedeploy.Options{
		Host: *host, Name: *name, D1Location: *d1Location, BundleDir: *bundleDir, Version: *version, DefaultVersion: edgeDefaultVersion(),
		Resume: *resume, DryRun: *dryRun, Rollback: *rollback, InsecureSkipSignature: *skipSignature, AllowOlder: *allowOlder,
		Token: os.Getenv("CLOUDFLARE_API_TOKEN"), PublicKey: pub,
	}, out)
}

// edgeParseError prints the usage for -h and returns the parse error otherwise (flag output is discarded, so -h would be silent).
func edgeParseError(err error, out io.Writer) error {
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(out, edgeUsage)
		return nil
	}
	return fmt.Errorf("%w\n%s", err, edgeUsage)
}

func runEdgeSetupLink(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("mistgate edge setup-link", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	file := fs.String("file", "", "local edge deployment file")
	if err := fs.Parse(args); err != nil {
		return edgeParseError(err, out)
	}
	if fs.NArg() != 0 || *file == "" {
		return errors.New(edgeUsage)
	}
	return edgedeploy.SetupLink(*file, out)
}

func runEdgeResetLogin(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("mistgate edge reset-login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	file := fs.String("file", "", "local edge deployment file")
	admin := fs.String("admin", "", "admin login to prefill on the recovery page (edge uses a login, not an admin ID)")
	dryRun := fs.Bool("dry-run", false, "show the secret upload plan without making a Cloudflare request")
	if err := fs.Parse(args); err != nil {
		return edgeParseError(err, out)
	}
	if fs.NArg() != 0 || *file == "" {
		return errors.New(edgeUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return edgedeploy.ResetLogin(ctx, edgedeploy.RecoveryOptions{
		StatePath: *file, Token: os.Getenv("CLOUDFLARE_API_TOKEN"), AdminLogin: *admin, DryRun: *dryRun,
	}, out)
}

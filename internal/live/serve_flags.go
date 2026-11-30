package live

import (
	"flag"

	"github.com/sho-hata/crit/internal/clicmd"
	"github.com/sho-hata/crit/internal/config"
)

type serverFlagSet struct {
	port        config.PortRange
	host        string
	noOpen      bool
	showVersion bool
	outputDir   string
	quiet       bool
	noIgnore    bool
	baseBranch  string
	vcsOverride string
	planDir     string
	planName    string
	fileArgs    []string
	prSpec      string
	rangeSpec   string
	scopeSpec   string
	remoteFiles bool
	liveOrigin  string
	previewFile string
}

func parseServerFlags(args []string) serverFlagSet {
	fs := flag.NewFlagSet("crit", flag.ExitOnError)
	var port config.PortRange
	fs.Var(&port, "port", "")
	fs.Var(&port, "p", "")
	host := fs.String("host", "", "")
	noOpen := fs.Bool("no-open", false, "")
	showVersion := fs.Bool("version", false, "")
	fs.BoolVar(showVersion, "v", false, "")
	outputDir := fs.String("output", "", "")
	fs.StringVar(outputDir, "o", "", "")
	quiet := fs.Bool("quiet", false, "")
	fs.BoolVar(quiet, "q", false, "")
	noIgnore := fs.Bool("no-ignore", false, "")
	baseBranch := fs.String("base-branch", "", "")
	vcsFlag := fs.String("vcs", "", "")
	planDir := fs.String("plan-dir", "", "")
	planName := fs.String("name", "", "")
	prSpec := fs.String("pr", "", "")
	rangeSpec := fs.String("range", "", "")
	scopeSpec := fs.String("scope", "", "")
	remoteFiles := fs.Bool("remote", false, "")
	liveOrigin := fs.String("live-origin", "", "")
	previewFile := fs.String("preview-file", "", "")
	// Keep in sync with the fs.Bool/fs.BoolVar registrations above.
	args = clicmd.ReorderFlagsFirst(args, map[string]bool{
		"no-open":   true,
		"version":   true,
		"v":         true,
		"quiet":     true,
		"q":         true,
		"no-ignore": true,
		"remote":    true,
	})
	fs.Parse(args)

	return serverFlagSet{
		port:        port,
		host:        *host,
		noOpen:      *noOpen,
		showVersion: *showVersion,
		outputDir:   *outputDir,
		quiet:       *quiet,
		noIgnore:    *noIgnore,
		baseBranch:  *baseBranch,
		vcsOverride: *vcsFlag,
		planDir:     *planDir,
		planName:    *planName,
		fileArgs:    fs.Args(),
		prSpec:      *prSpec,
		rangeSpec:   *rangeSpec,
		scopeSpec:   *scopeSpec,
		remoteFiles: *remoteFiles,
		liveOrigin:  *liveOrigin,
		previewFile: *previewFile,
	}
}

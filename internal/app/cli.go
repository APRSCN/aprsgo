// Package app coordinates server startup, reloads, upgrades and shutdown
package app

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/process"
	"github.com/APRSCN/aprsgo/internal/meta"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
)

type options struct {
	source         config.Source
	check, version bool
	pidFile        string
	user, root     string
	detach         bool
}

func parseOptions(args []string, out io.Writer) (options, error) {
	var o options
	f := flag.NewFlagSet(meta.ENName, flag.ContinueOnError)
	f.SetOutput(out)
	f.StringVar(&o.source.Path, "c", os.Getenv("APRSGO_CONFIG"), "configuration file (.yaml, .json or line-oriented directives, APRSGO_CONFIG)")
	f.BoolVar(&o.source.NoIS2, "no-is2", false, "disable binary links, upgrades and IS2 peer negotiation (APRSGO_NO_IS2)")
	f.BoolVar(&o.source.Tier2, "tier2", false, "enforce the local Tier 2 regional server profile at startup and reload (APRSGO_TIER2)")
	f.BoolVar(&o.check, "y", false, "validate configuration and certificates, including host file limits with -tier2, then exit")
	f.StringVar(&o.user, "u", "", "run as this unprivileged user on Unix")
	f.StringVar(&o.root, "t", "", "enter this root directory on Unix before reading configuration")
	f.BoolVar(&o.detach, "f", false, "start in a new session and wait for local readiness")
	f.StringVar(&o.source.LogName, "n", "", "log and PID file base name")
	f.StringVar(&o.source.LogDir, "r", "", "log directory for -o file")
	f.StringVar(&o.source.LogLevel, "e", "", "log level")
	f.StringVar(&o.source.LogOutput, "o", "", "log output (file, syslog, stdout or stderr)")
	f.StringVar(&o.pidFile, "p", "", "write the active process ID to this file")
	f.BoolVar(&o.version, "v", false, "show version")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	// Only consult the environment for switches omitted on the command line
	explicit := make(map[string]bool)
	f.Visit(func(option *flag.Flag) { explicit[option.Name] = true })
	for _, option := range []struct {
		flag, name string
		value      *bool
	}{
		{"tier2", "APRSGO_TIER2", &o.source.Tier2},
		{"no-is2", "APRSGO_NO_IS2", &o.source.NoIS2},
	} {
		if raw, ok := os.LookupEnv(option.name); ok && !explicit[option.flag] {
			value, err := strconv.ParseBool(raw)
			if err != nil {
				return o, fmt.Errorf("%w: %s: expected a boolean", config.ErrEnvironment, option.name)
			}
			*option.value = value
		}
	}
	if o.source.LogName != "" && !config.ValidLogName(o.source.LogName) {
		return o, errors.New("invalid log name")
	}
	if f.NArg() != 0 {
		return o, errors.New("unexpected positional arguments")
	}
	return o, nil
}

var errRootService = errors.New("run the regional or directive-mode service as an unprivileged account or specify -u")

func (o options) requiresServiceUser() bool {
	return !o.check && o.user == "" && (o.source.Tier2 || o.source.Directives())
}

// Run handles command-line options and starts the server with its bundled files.
// Version and configuration checks return without opening listeners.
func Run(args []string, files fs.FS) error {
	o, err := parseOptions(args, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if o.version {
		fmt.Println(meta.ServerText)
		return nil
	}
	if o.requiresServiceUser() && (os.Getuid() == 0 || os.Geteuid() == 0) {
		return errRootService
	}
	if o.detach && !o.check {
		return detach(o)
	}
	if err = enterServiceAccount(&o); err != nil {
		return err
	}
	if o.check {
		c, _, err := o.source.Read()
		if err != nil {
			return err
		}
		if err = listener.CheckConfig(c); err != nil {
			return err
		}
		if err = uplink.CheckConfig(c); err != nil {
			return err
		}
		if msg := c.KeyWarning(); msg != "" {
			fmt.Fprintln(os.Stderr, msg)
		}
		if o.source.Tier2 {
			if err := process.CheckFileLimit(c.Server.FileLimit); err != nil {
				return err
			}
			for _, warning := range config.Tier2Warnings(c) {
				fmt.Fprintln(os.Stderr, "warning:", warning)
			}
			fmt.Println("local regional profile OK (network access and operator approval still require verification)")
		}
		fmt.Println("configuration OK")
		return nil
	}
	return serve(o, files)
}

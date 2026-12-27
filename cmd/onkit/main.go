// Command onkit is the OpenNews Source Toolkit CLI.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Auchrio/opennews-toolkit/internal/metadata"
)

// cliVersion is stamped at build time via -ldflags "-X main.cliVersion=...".
var cliVersion = "0.1.0"

// silentExitError makes the process exit with a code without printing another
// error message (used after the command already reported the failure).
type silentExitError struct {
	code int
}

func (e *silentExitError) Error() string { return fmt.Sprintf("exit %d", e.code) }

func main() {
	os.Exit(runCLI(os.Args[1:]))
}

func runCLI(args []string) int {
	root := newRootCmd()
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		var silent *silentExitError
		if errors.As(err, &silent) {
			return silent.code
		}
		fmt.Fprintf(os.Stderr, "onkit: %v\n", err)
		return 1
	}
	return 0
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "onkit",
		Short: "Create, maintain, encrypt, and host an OpenNews source",
		Long: `onkit is a helper CLI for creating, maintaining, encrypting, and hosting an
OpenNews source. It manages an encrypted or plaintext source while authoring
files in plaintext and stays compatible with the OpenNews reader's
opennews-aes-gcm-v1 envelope.`,
		Version:       cliVersion,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	pf := root.PersistentFlags()
	pf.String("manifest", "", "manifest path inside the source (default: <dir>/manifest.json)")
	pf.String("key-env", "", "read the passphrase from this environment variable")
	pf.String("key-file", "", "read the passphrase from this file (0600 recommended)")
	pf.Bool("key-stdin", false, "read the passphrase from stdin")
	pf.String("key", "", "passphrase on the command line (insecure; prefer --key-env, --key-file, or --key-stdin)")
	pf.Bool("dry-run", false, "print planned changes without writing")
	pf.Bool("json", false, "machine-readable JSON output")
	pf.Bool("verbose", false, "detailed progress output")

	root.AddCommand(
		newInitCmd(),
		newAddCmd(),
		newAddDirCmd(),
		newRemoveCmd(),
		newAutofillCmd(),
		newListCmd(),
		newValidateCmd(),
		newEncryptCmd(),
		newDecryptCmd(),
		newServeCmd(),
	)
	return root
}

// cli carries resolved common flags and output streams for a command.
type cli struct {
	manifestFlag string
	dryRun       bool
	jsonOut      bool
	verbose      bool
	stdout       io.Writer
	stderr       io.Writer
	stdin        io.Reader
	flags        *pflag.FlagSet
}

func readCLI(cmd *cobra.Command) *cli {
	f := cmd.Flags()
	getString := func(name string) string {
		v, _ := f.GetString(name)
		return v
	}
	getBool := func(name string) bool {
		v, _ := f.GetBool(name)
		return v
	}
	return &cli{
		manifestFlag: getString("manifest"),
		dryRun:       getBool("dry-run"),
		jsonOut:      getBool("json"),
		verbose:      getBool("verbose"),
		stdout:       cmd.OutOrStdout(),
		stderr:       cmd.ErrOrStderr(),
		stdin:        cmd.InOrStdin(),
		flags:        f,
	}
}

type keyFlags struct {
	env   string
	file  string
	stdin bool
	key   string
}

func (c *cli) keyFlags() keyFlags {
	f := c.flags
	if f == nil {
		return keyFlags{}
	}
	env, _ := f.GetString("key-env")
	file, _ := f.GetString("key-file")
	key, _ := f.GetString("key")
	stdin, _ := f.GetBool("key-stdin")
	return keyFlags{env: env, file: file, stdin: stdin, key: key}
}

// resolveKey reads the passphrase from the configured source. Exactly one key
// source may be given. When required is false and no key flags are set it
// returns an empty string.
func (c *cli) resolveKey(required bool) (string, error) {
	kf := c.keyFlags()
	provided := 0
	if kf.env != "" {
		provided++
	}
	if kf.file != "" {
		provided++
	}
	if kf.stdin {
		provided++
	}
	if kf.key != "" {
		provided++
	}
	if provided > 1 {
		return "", fmt.Errorf("specify only one of --key-env, --key-file, --key-stdin, or --key")
	}
	var pass string
	switch {
	case kf.env != "":
		value, ok := os.LookupEnv(kf.env)
		if !ok || value == "" {
			return "", fmt.Errorf("environment variable %s is not set or empty", kf.env)
		}
		pass = value
	case kf.file != "":
		data, err := os.ReadFile(kf.file)
		if err != nil {
			return "", fmt.Errorf("read key file: %w", err)
		}
		pass = strings.TrimRight(string(data), "\r\n")
		if strings.TrimSpace(pass) == "" {
			return "", fmt.Errorf("key file %s is empty", kf.file)
		}
		if runtime.GOOS != "windows" {
			if info, err := os.Stat(kf.file); err == nil && info.Mode().Perm()&0o077 != 0 {
				c.warnf("key file %s is readable by other users; chmod 600 is recommended", kf.file)
			}
		}
	case kf.stdin:
		data, err := io.ReadAll(c.stdin)
		if err != nil {
			return "", fmt.Errorf("read passphrase from stdin: %w", err)
		}
		pass = strings.TrimRight(string(data), "\r\n")
		if pass == "" {
			return "", fmt.Errorf("no passphrase was provided on stdin")
		}
	case kf.key != "":
		c.warnf("--key exposes the passphrase in process arguments; prefer --key-env, --key-file, or --key-stdin")
		pass = kf.key
	}
	if pass == "" {
		if required {
			return "", fmt.Errorf("passphrase required: use --key-env, --key-file, or --key-stdin")
		}
		return "", nil
	}
	return pass, nil
}

func (c *cli) printf(format string, args ...any) {
	fmt.Fprintf(c.stdout, format, args...)
}

func (c *cli) vlogf(format string, args ...any) {
	if c.verbose {
		fmt.Fprintf(c.stderr, "onkit: "+format+"\n", args...)
	}
}

func (c *cli) warnf(format string, args ...any) {
	fmt.Fprintf(c.stderr, "warning: "+format+"\n", args...)
}

func (c *cli) printJSON(v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(c.stdout, string(raw))
	return err
}

func dirArg(args []string) string {
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		return args[0]
	}
	return "."
}

func printFillReport(c *cli, report metadata.FillReport) {
	if len(report.Missing) > 0 {
		c.warnf("missing required metadata: %s", strings.Join(report.Missing, ", "))
	}
	if c.verbose && len(report.Filled) > 0 {
		parts := make([]string, 0, len(report.Filled))
		for _, ch := range report.Filled {
			parts = append(parts, fmt.Sprintf("%s (%s)", ch.Field, ch.Source))
		}
		c.vlogf("filled: %s", strings.Join(parts, ", "))
	}
}

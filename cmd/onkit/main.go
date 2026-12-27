// Command onkit is the OpenNews Source Toolkit CLI.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

// resolveKey reads the passphrase for a single-source operation. When required
// is false and no key flags are set it returns an empty string.
func (c *cli) resolveKey(required bool) (string, error) {
	pass, _, err := c.resolveKeys(nil, required)
	return pass, err
}

// resolveKeys reads the passphrase configuration for one source (sources is
// empty) or for a multi-source root (sources lists sub-source names).
func (c *cli) resolveKeys(sources []string, required bool) (string, map[string]string, error) {
	return resolveKeySet(c.keyFlags(), sources, required, c.stdin, c.warnf)
}

// sourceEnvSuffix converts a sub-source directory name into an environment
// variable suffix (upper case, non-alphanumeric characters replaced with "_").
func sourceEnvSuffix(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

func readPassphraseFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read key file: %w", err)
	}
	pass := strings.TrimRight(string(data), "\r\n")
	if strings.TrimSpace(pass) == "" {
		return "", fmt.Errorf("key file %s is empty", path)
	}
	return pass, nil
}

// resolveKeySet implements passphrase resolution from the key flags.
//
// For a single source (sources empty) one passphrase is returned. For a
// multi-source root:
//   - --key-env NAME accepts per-source overrides via NAME_<SOURCE>
//     environment variables (falling back to NAME);
//   - --key-file may be a directory containing one file per source named after
//     the source (otherwise the single file is shared by every source);
//   - --key-stdin and --key apply one passphrase to every source.
func resolveKeySet(kf keyFlags, sources []string, required bool, stdin io.Reader, warnf func(string, ...any)) (string, map[string]string, error) {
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
		return "", nil, fmt.Errorf("specify only one of --key-env, --key-file, --key-stdin, or --key")
	}
	switch {
	case kf.env != "":
		if len(sources) == 0 {
			value, ok := os.LookupEnv(kf.env)
			if !ok || value == "" {
				return "", nil, fmt.Errorf("environment variable %s is not set or empty", kf.env)
			}
			return value, nil, nil
		}
		defaultVal, _ := os.LookupEnv(kf.env)
		perSource := make(map[string]string)
		var missing []string
		for _, name := range sources {
			overrideVar := kf.env + "_" + sourceEnvSuffix(name)
			if v, ok := os.LookupEnv(overrideVar); ok && v != "" {
				perSource[name] = v
				continue
			}
			if defaultVal == "" {
				missing = append(missing, fmt.Sprintf("%s or %s", overrideVar, kf.env))
			}
		}
		if len(missing) > 0 && required {
			return "", nil, fmt.Errorf("passphrase environment variable is not set for %d source(s): set %s", len(missing), strings.Join(missing, ", "))
		}
		if defaultVal == "" && len(perSource) == 0 {
			return "", nil, fmt.Errorf("environment variable %s is not set or empty", kf.env)
		}
		return defaultVal, perSource, nil
	case kf.file != "":
		info, err := os.Stat(kf.file)
		if err != nil {
			return "", nil, fmt.Errorf("read key file: %w", err)
		}
		if info.IsDir() {
			if len(sources) == 0 {
				return "", nil, fmt.Errorf("key file %s is a directory; expected a regular file", kf.file)
			}
			perSource := make(map[string]string)
			var missing []string
			for _, name := range sources {
				p := filepath.Join(kf.file, name)
				if _, statErr := os.Stat(p); statErr != nil {
					if os.IsNotExist(statErr) {
						missing = append(missing, p)
						continue
					}
					return "", nil, fmt.Errorf("read key file: %w", statErr)
				}
				pass, err := readPassphraseFile(p)
				if err != nil {
					return "", nil, err
				}
				perSource[name] = pass
			}
			if len(missing) > 0 && required {
				return "", nil, fmt.Errorf("key file is missing for %d source(s): %s", len(missing), strings.Join(missing, ", "))
			}
			if len(perSource) == 0 {
				return "", nil, fmt.Errorf("no key files found in %s (expected one file per source: %s)", kf.file, strings.Join(sources, ", "))
			}
			return "", perSource, nil
		}
		pass, err := readPassphraseFile(kf.file)
		if err != nil {
			return "", nil, err
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 && warnf != nil {
			warnf("key file %s is readable by other users; chmod 600 is recommended", kf.file)
		}
		return pass, nil, nil
	case kf.stdin:
		data, err := io.ReadAll(stdin)
		if err != nil {
			return "", nil, fmt.Errorf("read passphrase from stdin: %w", err)
		}
		pass := strings.TrimRight(string(data), "\r\n")
		if pass == "" {
			return "", nil, fmt.Errorf("no passphrase was provided on stdin")
		}
		return pass, nil, nil
	case kf.key != "":
		if warnf != nil {
			warnf("--key exposes the passphrase in process arguments; prefer --key-env, --key-file, or --key-stdin")
		}
		return kf.key, nil, nil
	}
	if required {
		return "", nil, fmt.Errorf("passphrase required: use --key-env, --key-file, or --key-stdin")
	}
	return "", nil, nil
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

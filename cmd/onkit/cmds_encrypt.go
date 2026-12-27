package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Auchrio/opennews-toolkit/internal/source"
)

func newEncryptCmd() *cobra.Command {
	var opts source.EncryptOptions
	cmd := &cobra.Command{
		Use:   "encrypt <src>",
		Short: "Encrypt a plaintext source into a publish directory",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			if strings.TrimSpace(opts.Out) == "" {
				return fmt.Errorf("--out is required")
			}
			paths, err := source.ResolvePaths(dirArg(args), c.manifestFlag)
			if err != nil {
				return err
			}
			pass, err := c.resolveKey(!c.dryRun)
			if err != nil {
				return err
			}
			opts.Passphrase = pass
			opts.DryRun = c.dryRun
			c.vlogf("source root: %s", paths.Root)
			res, err := source.Encrypt(paths, opts)
			if err != nil {
				return err
			}
			if c.jsonOut {
				return c.printJSON(res)
			}
			for _, w := range res.Warnings {
				c.warnf("%s", w)
			}
			verb := "wrote"
			if res.DryRun {
				verb = "would write"
			}
			for _, f := range res.Files {
				c.printf("  %s %s\n", verb, f)
			}
			c.printf("Encrypted %d story(ies) into %s (manifest encrypted: %v)\n", res.StoryCount, res.Out, res.ManifestEncrypted)
			if res.DryRun {
				c.printf("(dry run: no files were written)\n")
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Out, "out", "", "publish output directory (required)")
	f.BoolVar(&opts.EncryptManifest, "encrypt-manifest", false, "encrypt manifest.json itself")
	f.BoolVar(&opts.AllAssets, "all-assets", false, "encrypt every file in images/, including unreferenced ones")
	f.BoolVar(&opts.KeepPlaintext, "keep-plaintext", false, "also copy plaintext story and image files to the output")
	f.BoolVar(&opts.Force, "force", false, "replace a non-empty output directory")
	f.BoolVar(&opts.EncryptRemote, "encrypt-remote", false, "also append .encrypted to remote http(s) image URLs")
	return cmd
}

func newDecryptCmd() *cobra.Command {
	var opts source.DecryptOptions
	cmd := &cobra.Command{
		Use:   "decrypt <publish>",
		Short: "Decrypt a publish directory back into an editable source",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			if strings.TrimSpace(opts.Out) == "" {
				return fmt.Errorf("--out is required")
			}
			paths, err := source.ResolvePaths(dirArg(args), c.manifestFlag)
			if err != nil {
				return err
			}
			pass, err := c.resolveKey(false)
			if err != nil {
				return err
			}
			opts.Passphrase = pass
			opts.DryRun = c.dryRun
			c.vlogf("publish root: %s", paths.Root)
			res, err := source.Decrypt(paths, opts)
			if err != nil {
				return err
			}
			if c.jsonOut {
				return c.printJSON(res)
			}
			for _, w := range res.Warnings {
				c.warnf("%s", w)
			}
			verb := "wrote"
			if res.DryRun {
				verb = "would write"
			}
			for _, f := range res.Files {
				c.printf("  %s %s\n", verb, f)
			}
			c.printf("Restored %d file(s) into %s\n", len(res.Files), res.Out)
			if res.DryRun {
				c.printf("(dry run: no files were written)\n")
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Out, "out", "", "restored source output directory (required)")
	f.BoolVar(&opts.Force, "force", false, "replace a non-empty output directory")
	return cmd
}

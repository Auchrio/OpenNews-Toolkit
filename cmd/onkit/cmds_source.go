package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Auchrio/opennews-toolkit/internal/source"
)

func newInitCmd() *cobra.Command {
	var title, author, description string
	var force bool
	cmd := &cobra.Command{
		Use:   "init [dir]",
		Short: "Create a source directory with an empty manifest",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			dir := dirArg(args)
			manifestPath, err := source.Init(dir, source.InitOptions{
				Title:        title,
				Description:  description,
				Author:       author,
				ManifestPath: c.manifestFlag,
				Force:        force,
			})
			if err != nil {
				return err
			}
			absDir, err := filepath.Abs(dir)
			if err != nil {
				absDir = dir
			}
			if c.jsonOut {
				return c.printJSON(map[string]string{"dir": absDir, "manifest": manifestPath})
			}
			c.printf("Initialized OpenNews source in %s\n", absDir)
			c.printf("Manifest: %s\n", manifestPath)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "source title")
	cmd.Flags().StringVar(&author, "author", "", "source author")
	cmd.Flags().StringVar(&description, "description", "", "source description")
	cmd.Flags().BoolVar(&force, "force", false, "recreate the manifest if it already exists")
	return cmd
}

func newAddCmd() *cobra.Command {
	var opts source.AddOptions
	cmd := &cobra.Command{
		Use:   "add <file>",
		Short: "Add one story file to the source manifest",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			paths, err := source.ResolvePaths("", c.manifestFlag)
			if err != nil {
				return err
			}
			opts.DryRun = c.dryRun
			c.vlogf("source root: %s", paths.Root)
			res, err := source.Add(paths, args[0], opts)
			if err != nil {
				return err
			}
			if c.jsonOut {
				return c.printJSON(res)
			}
			printFillReport(c, res.Fill)
			switch res.Action {
			case "added":
				c.printf("Added story %s -> %s\n", res.ID, res.Path)
			case "replaced":
				c.printf("Replaced story %s -> %s\n", res.ID, res.Path)
			case "skipped":
				c.printf("Skipped: %s\n", res.Message)
			case "conflict":
				c.printf("Conflict: %s\n", res.Message)
			default:
				c.printf("%s %s\n", res.Action, res.ID)
			}
			if res.DryRun {
				c.printf("(dry run: no files were written)\n")
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.SourceURL, "source-url", "", "canonical source URL for the story")
	f.StringVar(&opts.ID, "id", "", "explicit story ID (default: derived from URL or path)")
	f.StringVar(&opts.Title, "title", "", "story title override")
	f.StringVar(&opts.Author, "author", "", "story author override")
	f.StringVar(&opts.Preview, "preview", "", "story preview override")
	f.StringVar(&opts.PublishedAt, "published-at", "", "published date override (ISO 8601 or date)")
	f.StringVar(&opts.Thumbnail, "thumbnail", "", "thumbnail path, URL, or data URI override")
	f.StringVar(&opts.OnDuplicate, "on-duplicate", "skip", "duplicate handling: skip, replace, or error")
	f.BoolVar(&opts.NoAutofill, "no-autofill", false, "do not extract metadata from the file")
	f.IntVar(&opts.MaxPreview, "max-preview", 280, "maximum preview length in characters")
	f.BoolVar(&opts.FetchRemoteThumbnails, "fetch-remote-thumbnails", false, "download remote thumbnail images")
	f.BoolVar(&opts.Overwrite, "overwrite", false, "allow extracted metadata to overwrite existing values")
	return cmd
}

func newAddDirCmd() *cobra.Command {
	var opts source.AddDirOptions
	var autofill bool
	cmd := &cobra.Command{
		Use:   "add-dir <dir>",
		Short: "Batch-import Markdown and HTML stories from a folder",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			paths, err := source.ResolvePaths("", c.manifestFlag)
			if err != nil {
				return err
			}
			opts.DryRun = c.dryRun
			opts.NoAutofill = !autofill
			if opts.Encrypt {
				pass, err := c.resolveKey(!c.dryRun)
				if err != nil {
					return err
				}
				opts.Passphrase = pass
			}
			c.vlogf("source root: %s", paths.Root)
			res, err := source.AddDir(paths, args[0], opts)
			var dupErr *source.DuplicateError
			isDupErr := errors.As(err, &dupErr)
			if err != nil && !isDupErr {
				return err
			}
			if res == nil {
				return err
			}
			if c.jsonOut {
				if jerr := c.printJSON(res); jerr != nil {
					return jerr
				}
				if isDupErr {
					return &silentExitError{code: 1}
				}
				return nil
			}
			if isDupErr {
				c.printf("Aborted before writing anything: %d duplicate(s) found\n", len(dupErr.Conflicts))
			}
			w := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "FILE\tACTION\tID\tDETAIL")
			for _, item := range res.Items {
				detail := item.Reason
				if item.Encrypted {
					detail = strings.TrimSpace(detail + " encrypted")
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", item.File, item.Action, item.ID, detail)
			}
			w.Flush()
			c.printf("Added: %d, Replaced: %d, Skipped: %d, Conflicts: %d\n", res.Added, res.Replaced, res.Skipped, res.Conflicts)
			if res.DryRun {
				c.printf("(dry run: no files were written)\n")
			}
			for _, item := range res.Items {
				if len(item.Fill.Missing) > 0 {
					c.warnf("%s: missing required metadata: %s", item.File, strings.Join(item.Fill.Missing, ", "))
				}
			}
			if isDupErr {
				return &silentExitError{code: 1}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&opts.Recursive, "recursive", false, "walk subdirectories")
	f.StringVar(&opts.OnDuplicate, "on-duplicate", "skip", "duplicate handling: skip, replace, or error")
	f.BoolVar(&opts.Encrypt, "encrypt", false, "encrypt newly added or changed stories in place")
	f.BoolVar(&autofill, "autofill", true, "extract metadata from each file")
	f.StringVar(&opts.SourceURLFile, "source-url-file", "", "file mapping file names to source URLs (.tsv/.txt or JSON)")
	f.IntVar(&opts.MaxPreview, "max-preview", 280, "maximum preview length in characters")
	f.BoolVar(&opts.Overwrite, "overwrite", false, "allow extracted metadata to overwrite existing values")
	f.BoolVar(&opts.FetchRemoteThumbnails, "fetch-remote-thumbnails", false, "download remote thumbnail images")
	return cmd
}

func newRemoveCmd() *cobra.Command {
	var opts source.RemoveOptions
	cmd := &cobra.Command{
		Use:   "remove <id|url>",
		Short: "Remove a story from the manifest",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			paths, err := source.ResolvePaths("", c.manifestFlag)
			if err != nil {
				return err
			}
			opts.DryRun = c.dryRun
			res, err := source.Remove(paths, args[0], opts)
			if err != nil {
				return err
			}
			if c.jsonOut {
				return c.printJSON(res)
			}
			for _, w := range res.Warnings {
				c.warnf("%s", w)
			}
			if res.DryRun {
				c.printf("Would remove story %s (%s)\n", res.ID, res.Title)
			} else {
				c.printf("Removed story %s (%s)\n", res.ID, res.Title)
			}
			for _, f := range res.RemovedFiles {
				if res.DryRun {
					c.printf("  would delete %s\n", f)
				} else {
					c.printf("  deleted %s\n", f)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&opts.DeleteAssets, "delete-assets", false, "delete the story file and thumbnail when unreferenced")
	cmd.Flags().BoolVar(&opts.Force, "force", false, "delete shared assets even if other stories reference them")
	return cmd
}

func newAutofillCmd() *cobra.Command {
	var opts source.AutofillOptions
	var missingOnly bool
	cmd := &cobra.Command{
		Use:   "autofill [dir]",
		Short: "Fill missing metadata for stories in a source",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			if missingOnly && opts.Overwrite {
				return fmt.Errorf("choose either --overwrite or --missing-only")
			}
			paths, err := source.ResolvePaths(dirArg(args), c.manifestFlag)
			if err != nil {
				return err
			}
			opts.DryRun = c.dryRun
			c.vlogf("source root: %s", paths.Root)
			res, err := source.Autofill(paths, opts)
			if err != nil {
				return err
			}
			if c.jsonOut {
				return c.printJSON(res)
			}
			w := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
			hasSource := false
			for _, item := range res.Items {
				if item.Source != "" {
					hasSource = true
					break
				}
			}
			if hasSource {
				fmt.Fprintln(w, "SOURCE\tID\tLINK\tFILLED\tMISSING\tCHANGED\tNOTE")
			} else {
				fmt.Fprintln(w, "ID\tLINK\tFILLED\tMISSING\tCHANGED\tNOTE")
			}
			for _, item := range res.Items {
				filled := make([]string, 0, len(item.Report.Filled))
				for _, ch := range item.Report.Filled {
					filled = append(filled, ch.Field)
				}
				changed := "no"
				if item.Changed {
					changed = "yes"
				}
				note := item.Note
				if item.Error != "" {
					note = "error: " + item.Error
				}
				if hasSource {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", item.Source, item.ID, item.Link, strings.Join(filled, ", "), strings.Join(item.Report.Missing, ", "), changed, note)
				} else {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", item.ID, item.Link, strings.Join(filled, ", "), strings.Join(item.Report.Missing, ", "), changed, note)
				}
			}
			w.Flush()
			if res.Changed && res.DryRun {
				c.printf("(dry run: no files were written)\n")
			}
			if len(res.Discovered) > 0 {
				c.printf("Loose story files (not in manifest):\n")
				for _, d := range res.Discovered {
					title := d.Result.Title
					file := d.File
					if d.Source != "" {
						file = d.Source + "/" + file
					}
					c.printf("  %s\t%s\n", file, title)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&opts.Recursive, "recursive", false, "scan subdirectories for loose story files")
	cmd.Flags().BoolVar(&opts.Overwrite, "overwrite", false, "replace existing metadata with extracted values")
	cmd.Flags().BoolVar(&missingOnly, "missing-only", false, "only fill missing fields (the default)")
	cmd.Flags().IntVar(&opts.MaxPreview, "max-preview", 280, "maximum preview length in characters")
	cmd.Flags().BoolVar(&opts.FetchRemoteThumbnails, "fetch-remote-thumbnails", false, "download remote thumbnail images")
	return cmd
}

func newListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list [dir]",
		Short: "List stories in the manifest",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			paths, err := source.ResolvePaths(dirArg(args), c.manifestFlag)
			if err != nil {
				return err
			}
			res, err := source.List(paths)
			if err != nil {
				return err
			}
			if c.jsonOut {
				return c.printJSON(res)
			}
			w := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
			hasSource := false
			for _, row := range res.Stories {
				if row.Source != "" {
					hasSource = true
					break
				}
			}
			if hasSource {
				fmt.Fprintln(w, "SOURCE\tID\tFORMAT\tENCRYPTED\tPUBLISHED\tTITLE")
			} else {
				fmt.Fprintln(w, "ID\tFORMAT\tENCRYPTED\tPUBLISHED\tTITLE")
			}
			for _, row := range res.Stories {
				enc := "no"
				if row.Encrypted {
					enc = "yes"
				}
				pub := row.Published
				if len(pub) > 10 {
					pub = pub[:10]
				}
				if hasSource {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", row.Source, row.ID, row.Format, enc, pub, row.Title)
				} else {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", row.ID, row.Format, enc, pub, row.Title)
				}
			}
			w.Flush()
			return nil
		},
	}
	return cmd
}

func issueLocation(i source.ValidationIssue) string {
	switch {
	case i.StoryID != "" && i.Path != "":
		return fmt.Sprintf("story %s (%s)", i.StoryID, i.Path)
	case i.StoryID != "":
		return "story " + i.StoryID
	case i.Path != "":
		return i.Path
	default:
		return "manifest"
	}
}

func newValidateCmd() *cobra.Command {
	var deep bool
	cmd := &cobra.Command{
		Use:   "validate [dir]",
		Short: "Validate a source manifest, its references, and encrypted envelopes",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			paths, err := source.ResolvePaths(dirArg(args), c.manifestFlag)
			if err != nil {
				return err
			}
			pass, err := c.resolveKey(false)
			if err != nil {
				return err
			}
			res, err := source.Validate(paths, source.ValidateOptions{Deep: deep, Passphrase: pass})
			if err != nil {
				return err
			}
			if c.jsonOut {
				if jerr := c.printJSON(res); jerr != nil {
					return jerr
				}
			} else {
				for _, issue := range res.Errors {
					c.printf("ERROR [%s] %s: %s\n", issue.Code, issueLocation(issue), issue.Message)
				}
				for _, w := range res.Warnings {
					c.printf("warning [%s] %s: %s\n", w.Code, issueLocation(w), w.Message)
				}
				if res.OK {
					c.printf("OK: %d story(ies) validated", res.Stories)
					if len(res.Warnings) > 0 {
						c.printf(" (%d warning(s))", len(res.Warnings))
					}
					c.printf("\n")
				} else {
					c.printf("Validation failed: %d error(s), %d warning(s)\n", len(res.Errors), len(res.Warnings))
				}
			}
			if !res.OK {
				return &silentExitError{code: 1}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&deep, "deep", false, "decrypt and validate every envelope and image reference")
	return cmd
}

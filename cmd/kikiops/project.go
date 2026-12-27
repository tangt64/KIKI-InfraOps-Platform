package main

import (
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"kiki-ops/internal/gitproject"
	"strings"
)

type projectFile = gitproject.File

var readProject = gitproject.Read
var readRemoteProject = gitproject.Remote
var gitCommit = gitproject.Commit

func projectCommand(c *client) *cobra.Command {
	var repo, rev, inventory, group, remote, pin string
	var create, save bool
	cmd := &cobra.Command{Use: "project FILE.yml", Short: "Preview builder blocks from a committed Git revision", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if inventory == "" || group == "" || group == "all" {
			return errors.New("choose --inventory and --group explicitly")
		}
		if (remote != "" && (create || save) && pin == "") || (pin != "" && !gitCommit.MatchString(pin)) {
			return errors.New("provide the full preview commit with --pin")
		}
		var config projectFile
		var sha string
		var err error
		if remote != "" {
			config, sha, err = readRemoteProject(cmd.Context(), repo, remote, rev, args[0])
		} else {
			config, sha, err = readProject(cmd.Context(), repo, rev, args[0])
		}
		if err != nil {
			return err
		}
		if pin != "" && !strings.EqualFold(pin, sha) {
			return errors.New("Git commit changed; preview again before creating a draft")
		}
		endpoint := "/api/jobs/builder/preview"
		if create {
			endpoint = "/api/jobs/builder"
		}
		payload := map[string]any{"title": fmt.Sprintf("%s [%s]", config.Title, sha[:12]), "inventory": inventory, "group": group, "blocks": config.Blocks}
		if save {
			endpoint = "/api/builder/revisions"
			payload["git_commit"] = sha
			payload["git_file"] = args[0]
			payload["dialogue"] = []string{}
		}
		result, err := c.request(cmd.Context(), "POST", endpoint, payload)
		if err != nil {
			return err
		}
		return display(cmd.OutOrStdout(), c.format, map[string]any{"commit": sha, "file": args[0], "result": result}, nil)
	}}
	cmd.Flags().StringVar(&repo, "repo", ".", "Local Git checkout")
	cmd.Flags().StringVar(&remote, "remote", "", "Fetch a configured Git remote in a temporary bare repository")
	cmd.Flags().StringVar(&pin, "pin", "", "Expected full commit ID (required for remote --create)")
	cmd.Flags().StringVar(&rev, "ref", "HEAD", "Branch, tag or commit")
	cmd.Flags().StringVar(&inventory, "inventory", "", "Inventory")
	cmd.Flags().StringVar(&group, "group", "", "Target group")
	cmd.Flags().BoolVar(&create, "create", false, "Create an unapproved draft")
	cmd.Flags().BoolVar(&save, "save", false, "Save a Git snapshot in the web builder without creating a job")
	cmd.MarkFlagsMutuallyExclusive("save", "create")
	return cmd
}

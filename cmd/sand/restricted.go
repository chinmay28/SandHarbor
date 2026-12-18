package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/chinmay28/SandHarbor/internal/vault"
)

// The restricted-files commands.
//
// A restricted file is listed like any other and its contents are not read
// without a second password: SAND_RESTRICTED_PASSWORD for scripts. Each
// command is its own process, so restricted files are open for as long as one
// command runs and no longer — 'sand get' asks for the password when the file
// it is getting turns out to be restricted.

// restrictedTag marks a restricted row in a listing.
const restrictedTag = "  [restricted]"

func restrictedCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "restricted",
		Short: "Files that are listed but not read without a second password",
		Long: `A restricted file or folder is listed like any other — name, size, dates —
and its contents are not read, by any command, the web UI, WebDAV or a TV, and
its thumbnail is not shown, until restricted files are opened with a password of
their own. In the web UI they then stay open until none has been read for a
while; here, for as long as one command runs.

A folder that is restricted restricts everything in it, and everything stored
into it later. A file moved out of a restricted folder stays restricted.

Marking needs nothing but the vault; unmarking needs the restricted-files
password, since unmarking is reading.

This is a lock on what SAND serves, not encryption under a second key: what
must be unreadable to somebody with the main password belongs in a sub vault.

    sand restricted passwd
    sand restricted mark /Diaries
    sand ls /                      # Diaries/  [restricted]
    sand get /Diaries/2019.txt     # asks for the restricted-files password
    sand restricted unmark /Diaries`,
	}
	cmd.AddCommand(restrictedStatusCmd(), restrictedPasswdCmd(), restrictedRemoveCmd(),
		restrictedMarkCmd(true), restrictedMarkCmd(false))
	return cmd
}

func restrictedStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Say whether a password for restricted files is set",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := openVault(cmd)
			if err != nil {
				return err
			}
			defer v.Lock()
			status, err := v.RestrictionStatus()
			if err != nil {
				return err
			}
			if status.Configured {
				fmt.Println("A password for restricted files is set.")
			} else {
				fmt.Println("No password for restricted files is set — 'sand restricted passwd' sets one.")
			}
			return nil
		},
	}
}

func restrictedPasswdCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "passwd",
		Short: "Set the password for restricted files, or change it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := openVault(cmd)
			if err != nil {
				return err
			}
			defer closeVault(v)

			status, err := v.RestrictionStatus()
			if err != nil {
				return err
			}
			current := ""
			if status.Configured {
				if current, err = readPasswordFrom("SAND_RESTRICTED_PASSWORD",
					"Current password for restricted files: "); err != nil {
					return err
				}
			}
			next, err := readNewPasswordFrom("SAND_NEW_RESTRICTED_PASSWORD", "New password for restricted files: ")
			if err != nil {
				return err
			}
			if err := v.SetRestrictionPassword(current, next); err != nil {
				return err
			}
			if status.Configured {
				fmt.Println("Changed the password for restricted files.")
			} else {
				fmt.Println("Set the password for restricted files. 'sand restricted mark <path>' restricts a file or folder.")
			}
			return nil
		},
	}
}

func restrictedRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove-password",
		Short: "Take the restricted-files password away, once nothing is restricted",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := openVault(cmd)
			if err != nil {
				return err
			}
			defer closeVault(v)
			password, err := readPasswordFrom("SAND_RESTRICTED_PASSWORD", "Password for restricted files: ")
			if err != nil {
				return err
			}
			if err := v.RemoveRestrictionPassword(password); err != nil {
				return err
			}
			fmt.Println("Removed the password for restricted files.")
			return nil
		},
	}
}

func restrictedMarkCmd(on bool) *cobra.Command {
	use, short := "mark <path>...", "Restrict files or folders"
	if !on {
		use, short = "unmark <path>...", "Stop restricting files or folders (needs the restricted-files password)"
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			v, scope, err := openVaultIn(cmd)
			if err != nil {
				return err
			}
			defer closeVault(v)
			if !on {
				if err := openRestrictedFiles(v); err != nil {
					return err
				}
			}
			for _, target := range args {
				mark, err := v.SetRestricted(scope, target, on)
				if err != nil {
					return fmt.Errorf("%s: %w", target, err)
				}
				fmt.Println(describeMark(mark))
			}
			return nil
		},
	}
	cmd.Flags().String("in", "", "the sub vault the paths are in")
	return cmd
}

// describeMark says what marking or unmarking did, in a line.
func describeMark(m vault.RestrictMark) string {
	verb := "Restricted"
	if !m.Restricted {
		verb = "Unrestricted"
	}
	if !m.Folder {
		return fmt.Sprintf("%s %s", verb, m.Path)
	}
	noun := "files"
	if m.Files == 1 {
		noun = "file"
	}
	return fmt.Sprintf("%s %s and the %d %s in it", verb, m.Path, m.Files, noun)
}

// openRestrictedFiles asks for the restricted-files password and opens them
// for the rest of this command.
func openRestrictedFiles(v *vault.Vault) error {
	password, err := readPasswordFrom("SAND_RESTRICTED_PASSWORD", "Password for restricted files: ")
	if err != nil {
		return err
	}
	if _, err := v.OpenRestricted(password, vault.MaxRestrictedIdle); err != nil {
		if errors.Is(err, vault.ErrWrongPassword) {
			return errors.New("wrong password for restricted files")
		}
		return err
	}
	return nil
}

package cli

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"text/tabwriter"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/siteuser"
)

// Hooks for testing.
var (
	userRuntimeGOOS           = runtime.GOOS
	userOsGeteuid             = os.Geteuid
	userListUsersFn           = siteuser.ListUsers
	userCreateUserFn          = siteuser.CreateUser
	userCreateUserForWebDirFn = siteuser.CreateUserForWebDir
	userDeleteUserFn          = siteuser.DeleteUser
	userSSHDConfigFile        = "/etc/ssh/sshd_config"
	userSSHSocketPorts        = siteuser.SSHSocketPorts
)

// UserCommand manages SFTP users for domains.
type UserCommand struct{}

func (u *UserCommand) Name() string        { return "user" }
func (u *UserCommand) Description() string { return "Manage SFTP users for domains" }

func (u *UserCommand) Help() string {
	return `Subcommands:
  list                    List all site SFTP users
  add <domain>            Create SFTP user for a domain
  remove <domain>         Remove SFTP user (keeps files)

Creates chroot-jailed SFTP users that can only upload to their domain's
public_html directory. Requires root.

Examples:
  uwas user add example.com       # Creates user, shows SFTP credentials
  uwas user list                  # List all site users
  uwas user remove example.com    # Remove user, keep files`
}

func (u *UserCommand) Run(args []string) error {
	if len(args) == 0 {
		fmt.Println(u.Help())
		return nil
	}

	switch args[0] {
	case "list":
		return u.list()
	case "add":
		if len(args) < 2 {
			return fmt.Errorf("domain required: uwas user add <domain>")
		}
		return u.add(args[1])
	case "remove", "rm", "delete":
		if len(args) < 2 {
			return fmt.Errorf("domain required: uwas user remove <domain>")
		}
		return u.remove(args[1])
	default:
		return fmt.Errorf("unknown subcommand %q (use: list, add, remove)", args[0])
	}
}

func (u *UserCommand) list() error {
	users := userListUsersFn()
	if len(users) == 0 {
		fmt.Println("No site users configured.")
		fmt.Println("Create one with: uwas user add <domain>")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "USERNAME\tDOMAIN\tWEB DIR\n")
	for _, user := range users {
		fmt.Fprintf(w, "%s\t%s\t%s\n", user.Username, user.Domain, user.WebDir)
	}
	w.Flush()
	return nil
}

func (u *UserCommand) add(domain string) error {
	if userRuntimeGOOS == "windows" {
		return fmt.Errorf("user management not supported on Windows")
	}
	if userOsGeteuid() != 0 {
		return fmt.Errorf("root required — run: sudo uwas user add %s", domain)
	}

	// Resolve the domain the way the admin API does: the configured domain's
	// root is the directory the site serves, and the configured spelling of the
	// host names the account. Building <web_root>/<host as typed>/public_html
	// chrooted the SFTP user onto a directory the site does not serve (F14301).
	webRoot := "/var/www"
	webDir := ""
	if cfgFile, found := findConfigFn(""); found {
		if cfg, err := config.Load(cfgFile); err == nil {
			if cfg.Global.WebRoot != "" {
				webRoot = cfg.Global.WebRoot
			}
			want := config.CanonicalHost(domain)
			for i := range cfg.Domains {
				if config.CanonicalHost(cfg.Domains[i].Host) == want {
					domain = cfg.Domains[i].Host
					webDir = cfg.Domains[i].Root
					break
				}
			}
		}
	}

	var (
		user     *siteuser.User
		password string
		err      error
	)
	if webDir != "" {
		user, password, err = userCreateUserForWebDirFn(webDir, domain)
	} else {
		user, password, err = userCreateUserFn(webRoot, domain)
	}
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}

	fmt.Println()
	fmt.Println("  \033[32m✓\033[0m SFTP user created")
	fmt.Println()
	fmt.Printf("    Domain:    %s\n", user.Domain)
	fmt.Printf("    Username:  %s\n", user.Username)
	fmt.Printf("    Password:  %s\n", password)
	fmt.Printf("    Web Root:  %s\n", user.WebDir)
	fmt.Println()
	fmt.Println("  \033[1mSFTP Connection:\033[0m")
	fmt.Printf("    Host:      %s\n", "your-server-ip")
	port := 22                    // unless sshd listens only elsewhere (F73336)
	ports := userSSHSocketPorts() // systemd's own, when it listens for sshd (F73527)
	if len(ports) == 0 {
		ports = siteuser.SSHPorts(userSSHDConfigFile)
	}
	if len(ports) > 0 && !slices.Contains(ports, 22) {
		port = ports[0]
	}
	fmt.Printf("    Port:      %d\n", port)
	fmt.Printf("    Username:  %s\n", user.Username)
	fmt.Printf("    Password:  %s\n", password)
	fmt.Println()
	fmt.Println("  Files uploaded to SFTP root appear in:")
	fmt.Printf("    %s\n", user.WebDir)
	fmt.Println()
	fmt.Println("  \033[33m!\033[0m Save these credentials — the password cannot be recovered.")
	fmt.Println()

	return nil
}

func (u *UserCommand) remove(domain string) error {
	if userRuntimeGOOS == "windows" {
		return fmt.Errorf("user management not supported on Windows")
	}
	if userOsGeteuid() != 0 {
		return fmt.Errorf("root required — run: sudo uwas user remove %s", domain)
	}

	// The account carries the site's own spelling of the host. A name without
	// an account was reported as removed, so SFTP access that a typing error
	// had left in place looked revoked (F73726).
	found := false
	for _, user := range userListUsersFn() {
		if config.CanonicalHost(user.Domain) == config.CanonicalHost(domain) {
			domain, found = user.Domain, true
			break
		}
	}
	if err := userDeleteUserFn(domain); err != nil {
		return fmt.Errorf("remove user: %w", err)
	}
	if !found {
		fmt.Printf("%s has no SFTP user, nothing was removed. See: uwas user list\n", domain)
		return nil
	}

	fmt.Printf("User for %s removed (files kept).\n", domain)
	return nil
}

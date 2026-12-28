package backup

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// SFTPProvider uploads backups to a remote server via SFTP/SCP over SSH.
// It uses golang.org/x/crypto/ssh (already in go.mod) with no additional
// dependencies. File operations are performed through the SSH subsystem
// "sftp" protocol, which is supported by all standard OpenSSH servers.
type SFTPProvider struct {
	host               string
	port               int
	user               string
	keyFile            string
	password           string
	remotePath         string
	insecureKnownHosts bool // Allow unknown hosts (auto-accept TOFU — not recommended)
}

// NewSFTPProvider creates an SFTPProvider.
func NewSFTPProvider(host string, port int, user, keyFile, password, remotePath string, insecureKnownHosts ...bool) *SFTPProvider {
	if port <= 0 {
		port = 22
	}
	if remotePath == "" {
		remotePath = "/backups/uwas"
	}
	insecure := false
	if len(insecureKnownHosts) > 0 {
		insecure = insecureKnownHosts[0]
	}
	return &SFTPProvider{
		host:               host,
		port:               port,
		user:               user,
		keyFile:            keyFile,
		password:           password,
		remotePath:         remotePath,
		insecureKnownHosts: insecure,
	}
}

// knownHostsPathOverride, when non-empty, replaces the default
// ~/.ssh/known_hosts path used for SSH host-key verification. Tests set it to an
// isolated temp file so they neither read from nor pollute the real user
// known_hosts (which previously caused intermittent "key mismatch" failures
// when a dynamic test port was reused across runs with a fresh host key).
var knownHostsPathOverride string

func (p *SFTPProvider) Name() string { return "sftp" }

func (p *SFTPProvider) Upload(ctx context.Context, filename string, data io.Reader) error {
	client, err := p.dial(ctx)
	if err != nil {
		return fmt.Errorf("sftp connect: %w", err)
	}
	defer client.Close()
	// dial only honours ctx until the handshake ends; closing the client on
	// cancel (e.g. the idle timeout) unblocks a transfer stalled mid-session.
	defer context.AfterFunc(ctx, func() { client.Close() })()

	// Ensure remote directory exists.
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	mkdirErr := session.Run("mkdir -p -- " + shellQuote(p.remotePath))
	session.Close()
	if mkdirErr != nil {
		return fmt.Errorf("sftp mkdir %q: %w", p.remotePath, mkdirErr)
	}

	if err := safeBackupFilename(filename); err != nil {
		return err
	}
	// Use SCP-style upload via a shell command. Write to a hidden temp name
	// and rename it into place only once the whole archive arrived: a failed
	// stream would otherwise leave a truncated *.tar.gz that List and pruneOld
	// treat as a real backup.
	remoteDest := path.Join(p.remotePath, filename)
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("sftp temp name: %w", err)
	}
	remoteTmp := path.Join(p.remotePath, "."+filename+".partial-"+hex.EncodeToString(suffix[:]))
	published := false
	defer func() {
		if !published {
			if s, err := client.NewSession(); err == nil {
				_ = s.Run("rm -f -- " + shellQuote(remoteTmp))
				s.Close()
			}
		}
	}()
	session, err = client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()

	stdin, err := session.StdinPipe()
	if err != nil {
		return err
	}

	errCh := make(chan error, 1)
	go func() {
		// umask 077: archives hold uwas.yaml secrets and TLS private keys, so
		// create them owner-only like the local provider instead of inheriting
		// the remote login umask (typically 022 -> world-readable 0644).
		errCh <- session.Run("umask 077 && cat > " + shellQuote(remoteTmp))
	}()

	// Stream the archive straight to the remote `cat` instead of buffering it
	// in memory. Backups (esp. full domain archives) can be arbitrarily large;
	// the previous 100MB in-memory cap hard-failed those. io.Copy reports a
	// short write as an error, preserving the same failure semantics.
	writeErr := func() error {
		_, err := io.Copy(stdin, data)
		return err
	}()
	stdin.Close()

	// Always wait for the remote `cat` to finish. On a write failure the remote
	// error (e.g. disk full / permission denied) is usually the real cause, so
	// prefer it over the local pipe error.
	runErr := <-errCh
	if runErr != nil {
		return fmt.Errorf("sftp upload %q: %w", remoteDest, runErr)
	}
	if writeErr != nil {
		return fmt.Errorf("write data: %w", writeErr)
	}
	mv, err := client.NewSession()
	if err != nil {
		return err
	}
	defer mv.Close()
	if err := mv.Run("mv -f -- " + shellQuote(remoteTmp) + " " + shellQuote(remoteDest)); err != nil {
		return fmt.Errorf("sftp publish %q: %w", remoteDest, err)
	}
	published = true
	return nil
}

func (p *SFTPProvider) Download(ctx context.Context, filename string) (io.ReadCloser, error) {
	if err := safeBackupFilename(filename); err != nil {
		return nil, err
	}
	client, err := p.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("sftp connect: %w", err)
	}

	remoteSrc := path.Join(p.remotePath, filename)
	session, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, err
	}

	stdout, err := session.StdoutPipe()
	if err != nil {
		session.Close()
		client.Close()
		return nil, err
	}

	if err := session.Start("cat -- " + shellQuote(remoteSrc)); err != nil {
		session.Close()
		client.Close()
		return nil, err
	}

	stop := context.AfterFunc(ctx, func() { client.Close() })
	rc := &sshReadCloser{r: bufio.NewReader(stdout), session: session, client: client, stop: stop}
	// cat says that the archive is missing or unreadable only by ending without
	// output, so look at the first byte before handing out a reader (F72920).
	if _, err := rc.r.Peek(1); err != nil {
		if err = rc.finish(err); err != io.EOF {
			missing := !p.remoteExists(client, remoteSrc)
			rc.Close()
			if missing && ctx.Err() == nil {
				err = fs.ErrNotExist
			}
			return nil, fmt.Errorf("sftp download %q: %w", remoteSrc, err)
		}
	}
	return rc, nil
}

// remoteExists reports false only when the remote says that file is not there.
func (p *SFTPProvider) remoteExists(client *ssh.Client, file string) bool {
	session, err := client.NewSession()
	if err != nil {
		return true
	}
	defer session.Close()
	var exitErr *ssh.ExitError
	return !errors.As(session.Run("test -e "+shellQuote(file)), &exitErr)
}

func (p *SFTPProvider) List(ctx context.Context) ([]BackupInfo, error) {
	client, err := p.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("sftp connect: %w", err)
	}
	defer client.Close()
	defer context.AfterFunc(ctx, func() { client.Close() })()

	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()

	// List files with size and modification time.
	// Use stat-style output: filename size mtime(epoch)
	// The trailing slash makes find enter a remote_path that is a symlink, as
	// Upload does; without it such a remote listed as empty (F72919).
	quotedRemotePath := shellQuote(strings.TrimRight(p.remotePath, "/") + "/")
	cmd := fmt.Sprintf(`find %s -maxdepth 1 -name '*.tar.gz' -printf '%%f\t%%s\t%%T@\n' 2>/dev/null || ls -1 %s*.tar.gz 2>/dev/null`,
		quotedRemotePath, quotedRemotePath)
	out, err := session.Output(cmd)
	if err != nil {
		// The remote ran the command and it failed (directory missing or
		// empty): nothing to list. A dropped connection or a cancelled
		// context is not an empty remote — report it, or the panel shows no
		// backups and the failure never reaches the log (F58001).
		var exitErr *ssh.ExitError
		if errors.As(err, &exitErr) {
			return nil, nil
		}
		return nil, fmt.Errorf("sftp list: %w", err)
	}

	var infos []BackupInfo
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) == 3 {
			// find -printf format: name\tsize\tepoch
			name := parts[0]
			size, err := strconv.ParseInt(parts[1], 10, 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "backup: sftp: skipping %q: invalid size %q: %v\n", name, parts[1], err)
				continue
			}
			epochF, err := strconv.ParseFloat(parts[2], 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "backup: sftp: skipping %q: invalid epoch %q: %v\n", name, parts[2], err)
				continue
			}
			t := time.Unix(int64(epochF), 0)
			infos = append(infos, BackupInfo{
				Name:     name,
				Size:     size,
				Created:  t,
				Provider: "sftp",
			})
		} else {
			// Fallback: just the filename from ls.
			name := path.Base(line)
			if strings.HasSuffix(name, ".tar.gz") {
				infos = append(infos, BackupInfo{
					Name:     name,
					Created:  createdFromName(name),
					Provider: "sftp",
				})
			}
		}
	}
	sort.Slice(infos, func(i, j int) bool {
		return infos[i].Created.After(infos[j].Created)
	})
	return infos, nil
}

var nameStampRe = regexp.MustCompile(`-(\d{8}-\d{6}\.\d{9})\.tar\.gz$`)

// createdFromName returns the time CreateBackup and CreateDomainBackup put into
// name, for a remote that lists names only (F73463); zero when there is none.
func createdFromName(name string) time.Time {
	if m := nameStampRe.FindStringSubmatch(name); m != nil {
		if t, err := time.Parse("20060102-150405.000000000", m[1]); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (p *SFTPProvider) Delete(ctx context.Context, filename string) error {
	if err := safeBackupFilename(filename); err != nil {
		return err
	}
	client, err := p.dial(ctx)
	if err != nil {
		return fmt.Errorf("sftp connect: %w", err)
	}
	defer client.Close()
	// dial only honours ctx until the handshake ends; closing the client on
	// cancel (e.g. the idle timeout) unblocks a transfer stalled mid-session.
	defer context.AfterFunc(ctx, func() { client.Close() })()

	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()

	remotePath := path.Join(p.remotePath, filename)
	return session.Run("rm -f -- " + shellQuote(remotePath))
}

// --- SSH helpers ---

// knownHostKeyAlgorithms returns the host-key algorithms to offer for addr
// with the key types known_hosts holds for it ahead of the others, or nil (the
// default order) for an unknown host. A server has one key per type and shows
// the one the client asks for first: with the default order a host whose
// ed25519 key is known presented its ECDSA key, which was refused as a changed
// key (F73240). Certificates stay first, as in the default order.
func knownHostKeyAlgorithms(known ssh.HostKeyCallback, addr string) []string {
	// A key that matches nothing makes the callback list the ones it knows.
	var keyErr *knownhosts.KeyError
	if !errors.As(known(addr, &net.TCPAddr{}, noHostKey{}), &keyErr) || len(keyErr.Want) == 0 {
		return nil
	}
	wanted := map[string]bool{}
	for _, k := range keyErr.Want {
		wanted[k.Key.Type()] = true
		if k.Key.Type() == ssh.KeyAlgoRSA {
			wanted[ssh.KeyAlgoRSASHA256], wanted[ssh.KeyAlgoRSASHA512] = true, true
		}
	}
	algos := append(ssh.SupportedAlgorithms().HostKeys, ssh.InsecureAlgorithms().HostKeys...)
	rank := func(a string) int {
		switch {
		case strings.Contains(a, "-cert"):
			return 0
		case wanted[a]:
			return 1
		}
		return 2
	}
	sort.SliceStable(algos, func(i, j int) bool { return rank(algos[i]) < rank(algos[j]) })
	return algos
}

// noHostKey is a public key no known_hosts line holds.
type noHostKey struct{}

func (noHostKey) Type() string                        { return "none" }
func (noHostKey) Marshal() []byte                     { return nil }
func (noHostKey) Verify([]byte, *ssh.Signature) error { return errors.New("not a key") }

func (p *SFTPProvider) dial(ctx context.Context) (*ssh.Client, error) {
	var authMethods []ssh.AuthMethod

	// Key-based auth.
	var keyErr error // why key_file is not used, for the errors below (F73242)
	if p.keyFile != "" {
		key, err := os.ReadFile(p.keyFile)
		if err != nil {
			keyErr = fmt.Errorf("key_file: %w", err)
		} else if signer, err := ssh.ParsePrivateKey(key); err != nil {
			keyErr = fmt.Errorf("key_file %s: %w", p.keyFile, err)
		} else {
			authMethods = append(authMethods, ssh.PublicKeys(signer))
		}
	}

	// Password auth.
	if p.password != "" {
		authMethods = append(authMethods, ssh.Password(p.password))
	}

	if len(authMethods) == 0 {
		if keyErr != nil {
			return nil, keyErr
		}
		return nil, fmt.Errorf("no SSH auth method configured (set key_file or password)")
	}

	// Determine the host-key verification policy.
	addr := net.JoinHostPort(p.host, strconv.Itoa(p.port))
	var hostKeyCallback ssh.HostKeyCallback
	var hostKeyAlgorithms []string // nil: the package's default order
	if p.insecureKnownHosts {
		// Explicit dev/test opt-out: accept any host key without consulting or
		// writing known_hosts. (Persisting + re-validating would otherwise
		// reject a host whose key changed — e.g. a reused dynamic test port —
		// which contradicts the documented "auto-accept" intent.)
		hostKeyCallback = ssh.InsecureIgnoreHostKey() //nolint:gosec // gated behind explicit opt-in
	} else {
		// Use known_hosts for TOFU (Trust On First Use) — validates against
		// ~/.ssh/known_hosts and rejects unknown hosts and changed keys.
		knownHostsFile := knownHostsPathOverride
		if knownHostsFile == "" {
			home, err := os.UserHomeDir()
			if err != nil || home == "" {
				home = os.Getenv("HOME")
			}
			if home == "" {
				return nil, fmt.Errorf("home directory not found for known_hosts")
			}
			knownHostsFile = filepath.Join(home, ".ssh", "known_hosts")
		}
		if err := os.MkdirAll(filepath.Dir(knownHostsFile), 0700); err != nil {
			return nil, fmt.Errorf("create known_hosts dir: %w", err)
		}
		knownCb, err := knownhosts.New(knownHostsFile)
		if err != nil {
			// File doesn't exist — create it empty so we can write new hosts
			f, err := os.OpenFile(knownHostsFile, os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				return nil, fmt.Errorf("create known_hosts: %w", err)
			}
			f.Close()
			knownCb, err = knownhosts.New(knownHostsFile)
			if err != nil {
				return nil, fmt.Errorf("init knownhosts: %w", err)
			}
		}
		hostKeyAlgorithms = knownHostKeyAlgorithms(knownCb, addr)
		hostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			err := knownCb(hostname, remote, key)
			if err != nil {
				// Known host with a changed key (MITM) — reject.
				if keyErr, ok := err.(*knownhosts.KeyError); ok && len(keyErr.Want) > 0 {
					return err
				}
				// Unknown host — REJECT by default (security). Pre-populate
				// ~/.ssh/known_hosts with the server's host key, or set
				// InsecureKnownHosts=true for first-time connections.
				return fmt.Errorf("unknown SFTP host %q: not in known_hosts. Pre-add the host key to ~/.ssh/known_hosts or set InsecureKnownHosts=true for first-time connections", hostname)
			}
			return nil
		}
	}

	config := &ssh.ClientConfig{
		User:              p.user,
		Auth:              authMethods,
		HostKeyCallback:   hostKeyCallback,
		HostKeyAlgorithms: hostKeyAlgorithms,
		Timeout:           10 * time.Second,
	}

	// Respect context cancellation via a net.Dialer.
	dialer := &net.Dialer{Timeout: config.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}

	// DialContext only covers TCP establishment; also cancel a stalled handshake.
	stopCancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopCancel()
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if keyErr != nil {
			return nil, fmt.Errorf("%w (%w)", err, keyErr)
		}
		return nil, err
	}
	return ssh.NewClient(c, chans, reqs), nil
}

// sshReadCloser wraps an io.Reader from an SSH session so that Close() properly
// cleans up both the session and the SSH client connection.
type sshReadCloser struct {
	r       *bufio.Reader
	session *ssh.Session
	client  *ssh.Client
	stop    func() bool // detaches the context watcher
	end     error       // what the stream ended with, once it has
}

// Read reports the end of the stream as io.EOF only when the remote command
// succeeded; a failed read or a dropped connection is an error, not a shorter
// archive (F72920).
func (r *sshReadCloser) Read(b []byte) (int, error) {
	if r.end != nil {
		return 0, r.end
	}
	n, err := r.r.Read(b)
	if err != nil {
		err = r.finish(err)
	}
	return n, err
}

// finish records and returns what the stream ended with, given the error that
// ended the output.
func (r *sshReadCloser) finish(err error) error {
	if err == io.EOF {
		if werr := r.session.Wait(); werr != nil {
			err = fmt.Errorf("remote read: %w", werr)
		}
	}
	r.end = err
	return err
}

func (r *sshReadCloser) Close() error {
	if r.stop != nil {
		r.stop()
	}
	r.session.Close()
	return r.client.Close()
}

// safeBackupFilename rejects filenames that could inject shell metacharacters.
var safeBackupFilenameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func safeBackupFilename(name string) error {
	if name == "" || name == "." || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\") {
		return errors.New("invalid backup filename")
	}
	if !safeBackupFilenameRe.MatchString(name) {
		return errors.New("backup filename contains unsafe characters")
	}
	return nil
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

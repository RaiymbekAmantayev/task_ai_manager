package intelligence

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/redact"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/sshutil"
)

const (
	sshMaxFileSize  = 2 << 20   // larger files are not parsed anyway
	sshMaxTotalSize = 300 << 20 // stop copying beyond this
)

// Files that carry no code logic and may be large or sensitive: never copied from a server.
var sshSkipExt = map[string]bool{
	".log": true, ".sqlite": true, ".sqlite3": true, ".db": true, ".dump": true, ".bak": true, ".zip": true, ".gz": true, ".tgz": true,
	".tar": true, ".rar": true, ".7z": true, ".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".mp4": true, ".mp3": true,
	".pdf": true, ".xlsx": true, ".docx": true, ".exe": true, ".so": true, ".bin": true, ".jar": true, ".war": true, ".class": true, ".pyc": true,
}

var sshSkipDirs = map[string]bool{"logs": true, "log": true, "tmp": true, "uploads": true, "storage": true, "backups": true, ".ssh": true}

type sshSyncResult struct {
	HostKey        string // SHA256 fingerprint of the server host key
	Files          int
	Bytes          int64
	SkippedSecrets []string // secret-like files that were not copied
	SkippedOther   int      // logs, archives, media, too large
	Digest         string   // 40-hex fingerprint of the copied tree (stands in for a commit SHA)
	Truncated      bool
}

var errHostKeyChanged = errors.New("ключ сервера изменился с момента первого подключения: возможна подмена сервера. Если сервер переустанавливали, сбросьте сохранённый ключ сервера в настройках репозитория")

// sshSync copies the source tree at t.Path into dir over read-only SFTP. Secret files (.env, keys,
// certificates), dependency folders, logs, archives and media are never downloaded. knownHostKey pins the
// server key after the first connection (trust on first use).
func sshSync(ctx context.Context, dir string, t sshutil.Target, privatePEM []byte, knownHostKey string) (*sshSyncResult, error) {
	signer, err := ssh.ParsePrivateKey(privatePEM)
	if err != nil {
		return nil, fmt.Errorf("cannot load the system SSH key: %w", err)
	}
	res := &sshSyncResult{}
	cfg := &ssh.ClientConfig{
		User: t.User,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			if knownHostKey != "" && fp != knownHostKey {
				return errHostKeyChanged
			}
			res.HostKey = fp
			return nil
		},
		Timeout: 20 * time.Second,
	}
	d := net.Dialer{Timeout: 20 * time.Second}
	nc, err := d.DialContext(ctx, "tcp", t.Addr())
	if err != nil {
		return nil, fmt.Errorf("нет соединения с %s: %w", t.Addr(), err)
	}
	c, chans, reqs, err := ssh.NewClientConn(nc, t.Addr(), cfg)
	if err != nil {
		nc.Close()
		if errors.Is(err, errHostKeyChanged) {
			return nil, errHostKeyChanged
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, fmt.Errorf("сервер не принял ключ системы: добавьте публичный ключ в ~/.ssh/authorized_keys пользователя %s (%w)", t.User, err)
		}
		return nil, fmt.Errorf("SSH: %w", err)
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()

	sc, err := sftp.NewClient(client)
	if err != nil {
		return nil, fmt.Errorf("SFTP недоступен (проверьте строку в authorized_keys): %w", err)
	}
	defer sc.Close()
	if st, err := sc.Stat(t.Path); err != nil {
		return nil, fmt.Errorf("папка %s недоступна: %w", t.Path, err)
	} else if !st.IsDir() {
		return nil, fmt.Errorf("%s — не папка", t.Path)
	}

	tmp := dir + ".incoming"
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o750); err != nil {
		return nil, err
	}
	var manifest []string
	var walk func(remote, rel string) error
	walk = func(remote, rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := sc.ReadDir(remote) // attributes are not followed through symlinks
		if err != nil {
			if rel == "" {
				return err
			}
			res.SkippedOther++
			return nil
		}
		for _, e := range entries {
			name := e.Name()
			relPath := path.Join(rel, name)
			remotePath := path.Join(remote, name)
			mode := e.Mode()
			switch {
			case mode&os.ModeSymlink != 0:
				continue // never follow links: they may point outside the project
			case e.IsDir():
				if SkipDir(name) || sshSkipDirs[strings.ToLower(name)] {
					continue
				}
				if err := walk(remotePath, relPath); err != nil {
					return err
				}
				continue
			case !mode.IsRegular():
				continue
			}
			if redact.IsDeniedFile(relPath) {
				res.SkippedSecrets = append(res.SkippedSecrets, relPath)
				continue
			}
			if sshSkipExt[strings.ToLower(path.Ext(name))] || e.Size() > sshMaxFileSize {
				res.SkippedOther++
				continue
			}
			if res.Files >= maxFiles || res.Bytes+e.Size() > sshMaxTotalSize {
				res.Truncated = true
				return nil
			}
			if err := sshCopy(sc, remotePath, filepath.Join(tmp, filepath.FromSlash(relPath))); err != nil {
				res.SkippedOther++
				continue
			}
			res.Files++
			res.Bytes += e.Size()
			manifest = append(manifest, fmt.Sprintf("%s\x00%d\x00%d", relPath, e.Size(), e.ModTime().Unix()))
		}
		return nil
	}
	if err := walk(t.Path, ""); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("чтение папки %s: %w", t.Path, err)
	}
	sort.Strings(manifest)
	h := sha1.New()
	for _, m := range manifest {
		io.WriteString(h, m+"\n")
	}
	res.Digest = hex.EncodeToString(h.Sum(nil))
	_ = os.RemoveAll(dir)
	if err := os.Rename(tmp, dir); err != nil {
		return nil, err
	}
	return res, nil
}

func sshCopy(sc *sftp.Client, remote, local string) error {
	if err := os.MkdirAll(filepath.Dir(local), 0o750); err != nil {
		return err
	}
	src, err := sc.Open(remote)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(local, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, io.LimitReader(src, sshMaxFileSize+1))
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	return err
}

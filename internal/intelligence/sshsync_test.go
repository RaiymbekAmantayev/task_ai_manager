package intelligence

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/sshutil"
)

// startSFTPServer runs an in-memory SSH server with an SFTP subsystem that accepts only clientKey.
func startSFTPServer(t *testing.T, clientSigner ssh.Signer, files map[string]string) (addr string, hostFP string) {
	t.Helper()
	clientKey := clientSigner.PublicKey()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if string(k.Marshal()) == string(clientKey.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("unknown key")
	}}
	cfg.AddHostKey(hostSigner)

	handlers := sftp.InMemHandler()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					nc.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					ch, creqs, err := nch.Accept()
					if err != nil {
						continue
					}
					go func() {
						for r := range creqs {
							ok := r.Type == "subsystem" && len(r.Payload) > 4 && string(r.Payload[4:]) == "sftp"
							_ = r.Reply(ok, nil)
							if ok {
								srv := sftp.NewRequestServer(ch, handlers)
								_ = srv.Serve()
								srv.Close()
								ch.Close()
								return
							}
						}
					}()
				}
			}()
		}
	}()
	addr = ln.Addr().String()
	seedFiles(t, addr, clientSigner, files)
	return addr, ssh.FingerprintSHA256(hostSigner.PublicKey())
}

// seedFiles uploads the fixture files through a normal SFTP client.
func seedFiles(t *testing.T, addr string, signer ssh.Signer, files map[string]string) {
	t.Helper()
	c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "seed", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	sc, err := sftp.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	for p, body := range files {
		if err := sc.MkdirAll(p[:strings.LastIndex(p, "/")]); err != nil {
			t.Fatal(err)
		}
		f, err := sc.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}

func TestSSHSyncSkipsSecretsAndPinsHostKey(t *testing.T) {
	priv, pubLine, err := sshutil.GenerateKey("pam-readonly")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pubLine, "ssh-ed25519 ") {
		t.Fatalf("public key line: %q", pubLine)
	}
	signer, err := ssh.ParsePrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	addr, fp := startSFTPServer(t, signer, map[string]string{
		"/srv/webhooks/index.js":            "app.post('/webhook/amo', handler)\n",
		"/srv/webhooks/src/handler.js":      "export function handler(req, res) {}\n",
		"/srv/webhooks/.env":                "AMO_TOKEN=very-secret\n",
		"/srv/webhooks/config/prod.key":     "-----BEGIN PRIVATE KEY-----\n",
		"/srv/webhooks/.env.example":        "AMO_TOKEN=\n",
		"/srv/webhooks/node_modules/x/a.js": "module.exports = 1\n",
		"/srv/webhooks/logs/today.log":      "token=abc\n",
		"/srv/webhooks/backup.sql.gz":       "binary",
		"/srv/webhooks/package.json":        `{"dependencies":{"express":"4"}}`,
	})
	host, port, _ := net.SplitHostPort(addr)
	target, err := sshutil.Parse(fmt.Sprintf("ssh://reader@%s:%s/srv/webhooks", host, port))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "copy")

	res, err := sshSync(context.Background(), dir, target, priv, "")
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if res.HostKey != fp {
		t.Fatalf("host key %q, want %q", res.HostKey, fp)
	}
	for _, want := range []string{"index.js", "src/handler.js", ".env.example", "package.json"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(want))); err != nil {
			t.Errorf("%s not copied: %v", want, err)
		}
	}
	for _, never := range []string{".env", "config/prod.key", "node_modules/x/a.js", "logs/today.log", "backup.sql.gz"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(never))); err == nil {
			t.Errorf("%s must not be copied", never)
		}
	}
	if len(res.SkippedSecrets) != 2 || res.Files != 4 || len(res.Digest) != 40 {
		t.Fatalf("unexpected result: %+v", res)
	}

	// second run with the pinned key works and gives the same digest
	res2, err := sshSync(context.Background(), dir, target, priv, fp)
	if err != nil || res2.Digest != res.Digest {
		t.Fatalf("resync: %v %+v", err, res2)
	}
	// a different server key is refused
	if _, err := sshSync(context.Background(), dir, target, priv, "SHA256:something-else"); !errors.Is(err, errHostKeyChanged) {
		t.Fatalf("want errHostKeyChanged, got %v", err)
	}
	// a key the server does not know is refused
	other, _, _ := sshutil.GenerateKey("other")
	if _, err := sshSync(context.Background(), dir, target, other, ""); err == nil || !strings.Contains(err.Error(), "authorized_keys") {
		t.Fatalf("want auth error, got %v", err)
	}
}

func TestSSHTargetParse(t *testing.T) {
	ok, err := sshutil.Parse("ssh://deploy@1.2.3.4:2222/var/www/webhooks/")
	if err != nil || ok.User != "deploy" || ok.Port != 2222 || ok.Path != "/var/www/webhooks" {
		t.Fatalf("parse: %+v %v", ok, err)
	}
	for _, bad := range []string{
		"ssh://deploy:secret@host/var/www/app", // password
		"ssh://host/var/www/app",               // no user
		"ssh://deploy@host/",                   // root
		"ssh://deploy@host/etc/nginx",          // system dir
		"ssh://deploy@host/var",                // too shallow
		"https://github.com/u/r",
	} {
		if _, err := sshutil.Parse(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

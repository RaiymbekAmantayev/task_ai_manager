// Package sshutil parses ssh:// source addresses and generates the read-only SSH key the system uses to
// copy source code from a server over SFTP. The private key never leaves the system (it is stored encrypted);
// the owner installs only the public key on the server, restricted to read-only SFTP.
package sshutil

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Target is a parsed ssh://user@host[:port]/absolute/path address.
type Target struct {
	User string
	Host string
	Port int
	Path string
}

func (t Target) Addr() string { return fmt.Sprintf("%s:%d", t.Host, t.Port) }

var forbiddenRoots = []string{"/etc", "/proc", "/sys", "/dev", "/boot", "/root/.ssh", "/var/lib", "/var/log"}

// Parse validates a source address. Passwords in the URL are refused; the path must be an absolute
// project directory (not "/" or a system directory).
func Parse(raw string) (Target, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" {
		return Target{}, errors.New("адрес должен быть вида ssh://пользователь@сервер:22/путь/к/коду")
	}
	if u.User == nil || u.User.Username() == "" {
		return Target{}, errors.New("укажите пользователя: ssh://пользователь@сервер/путь")
	}
	if _, hasPass := u.User.Password(); hasPass {
		return Target{}, errors.New("пароль в адресе не нужен и не принимается: доступ идёт по ключу, который создаёт система")
	}
	port := 22
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return Target{}, errors.New("неверный порт")
		}
		port = n
	}
	p := path.Clean("/" + strings.TrimPrefix(u.Path, "/"))
	if u.Path == "" || p == "/" || strings.Count(p, "/") < 2 {
		return Target{}, errors.New("укажите полный путь к папке с кодом, например /var/www/webhooks")
	}
	for _, f := range forbiddenRoots {
		if p == f || strings.HasPrefix(p, f+"/") {
			return Target{}, fmt.Errorf("папка %s не может быть источником кода", f)
		}
	}
	return Target{User: u.User.Username(), Host: u.Hostname(), Port: port, Path: p}, nil
}

// GenerateKey creates an ed25519 key pair. It returns the private key in OpenSSH PEM form and the
// public key in authorized_keys form ("ssh-ed25519 AAAA... comment").
func GenerateKey(comment string) (privatePEM []byte, publicKey string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, "", err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, "", err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp)))
	if comment != "" {
		line += " " + comment
	}
	return pem.EncodeToMemory(block), line, nil
}

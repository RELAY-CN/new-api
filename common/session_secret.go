package common

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// loadSessionSecret 优先使用部署密钥。未配置时将密钥留在本机数据目录，重启后继续验证原有会话。
func loadSessionSecret(sqliteDSN string) (string, error) {
	if secret := os.Getenv("SESSION_SECRET"); secret != "" {
		if secret == "random_string" {
			return "", errors.New(LogText("Please set SESSION_SECRET to a random string."))
		}
		return secret, nil
	}

	path, _, _ := strings.Cut(sqliteDSN, "?")
	if strings.HasPrefix(path, "file:") {
		u, err := url.Parse(path)
		if err != nil || u.User != nil || (u.Host != "" && u.Host != "localhost") {
			return "", errors.New("invalid local SQLite file URI")
		}
		path = u.Path
		if u.Opaque != "" {
			path, err = url.PathUnescape(u.Opaque)
			if err != nil {
				return "", err
			}
		}
		if runtime.GOOS == "windows" && strings.HasPrefix(path, "/") && filepath.VolumeName(path[1:]) != "" {
			path = path[1:]
		}
	}
	if path == "" || path == ":memory:" {
		path = "one-api.db"
	}
	// 目录只取决于数据库位置，切换工作目录或改用绝对路径不会换密钥。默认 data/ 已被 Git 和 Docker 排除。
	path = filepath.Join(filepath.Dir(path), "data", filepath.Base(path)+".session.key")
	const keyLength = 48
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := createSessionSecret(path, keyLength); err != nil {
			return "", err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() != keyLength || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return "", fmt.Errorf("invalid session key file or permissions: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, opened) {
		return "", errors.New("session key file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, keyLength+1))
	if err != nil {
		return "", err
	}
	decoded, err := base64.StdEncoding.DecodeString(string(data))
	if err != nil || len(data) != keyLength || len(decoded) != keyLength*3/4 {
		return "", fmt.Errorf("invalid session key file: %s", path)
	}
	return string(data), nil
}

// 先写完整再用硬链接原子发布，首次并发启动的进程只能读到同一个完整密钥。
func createSessionSecret(path string, keyLength int) error {
	secret, err := GenerateRandomKey(keyLength)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".session-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(secret)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Link(f.Name(), path); !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

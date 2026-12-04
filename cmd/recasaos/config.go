package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const mcpPath = "/v2/mcp/server"

// conn is a box's endpoint and a token of its AI access card.
type conn struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// endpoint makes the module's endpoint from what a person types: "192.168.1.20",
// "http://box/", or the endpoint itself.
func endpoint(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", errors.New("the box's address is empty")
	}
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("%q is not a box's address: give something like http://192.168.1.20", addr)
	}
	if path := strings.TrimRight(u.Path, "/"); path != "" && path != mcpPath {
		return "", fmt.Errorf("%q is not a box's address: give it without a path, like http://192.168.1.20", addr)
	}
	return u.Scheme + "://" + u.Host + mcpPath, nil
}

func configFile(e env) string { return filepath.Join(e.configDir, "recasaos", "config.json") }

// loadConn reads the connection: the two variables when both are set, else what login kept.
func loadConn(e env) (conn, error) {
	u, t := e.getenv("RECASAOS_URL"), strings.TrimSpace(e.getenv("RECASAOS_TOKEN"))
	switch {
	case u != "" && t != "":
		u, err := endpoint(u)
		return conn{URL: u, Token: t}, err
	case u != "" || t != "":
		// one alone would send the command to the box login kept, not to the one meant
		return conn{}, errors.New("RECASAOS_URL and RECASAOS_TOKEN go together: set both, or neither")
	case e.configDir == "":
		return conn{}, errors.New("this account has no configuration folder: set RECASAOS_URL and RECASAOS_TOKEN")
	}
	var c conn
	raw, err := os.ReadFile(configFile(e))
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil || c.URL == "" || c.Token == "" {
		return conn{}, errors.New("no box is connected: run recasaos login <box address> first")
	}
	return c, nil
}

// saveConn keeps the connection for this user only, written whole.
func saveConn(e env, c conn) error {
	if e.configDir == "" {
		return errors.New("this account has no configuration folder")
	}
	path := configFile(e)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(c)
	tmp := path + ".new"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	// an older file with wider rights keeps them through WriteFile
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

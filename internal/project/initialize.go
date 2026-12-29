package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// configFiles are the paths, relative to a workspace, of the devcontainer.json
// the devcontainer CLI finds by itself, in the order it looks for them.
var configFiles = []string{".devcontainer/devcontainer.json", ".devcontainer.json"}

// configFile returns the devcontainer.json in dir the devcontainer CLI finds
// by itself, or "" if there is none.
func configFile(dir string) string {
	for _, name := range configFiles {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// skipInitializeCommand returns devcontainer up arguments that leave out the
// initializeCommand of the workspace's own config, which the devcontainer
// CLI runs on the host, and a function that removes the files they refer
// to. The arguments pass a copy of the config without initializeCommand
// with --override-config; the CLI reads the config from the copy and
// resolves relative paths, the lockfile and the container's labels from the
// original. There are no arguments when the workspace has no config of its
// own or its config has no initializeCommand.
func (p *Project) skipInitializeCommand() ([]string, func(), error) {
	path := configFile(p.Workspace)
	if path == "" {
		return nil, func() {}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	config, command, err := withoutInitializeCommand(data)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if config == nil {
		return nil, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "devc-config-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	override := filepath.Join(dir, "devcontainer.json")
	if err := os.WriteFile(override, config, 0o600); err != nil {
		cleanup()
		return nil, nil, err
	}
	fmt.Fprintf(os.Stderr, "devc: not running the initializeCommand of %s on the host: %s\n", path, command)
	return []string{"--override-config", override}, cleanup, nil
}

// withoutInitializeCommand returns the devcontainer.json data, JSON with
// comments, as JSON without initializeCommand, and the command it had. It
// returns nil data when the config has no initializeCommand the
// devcontainer CLI would run: one that is missing or an empty string, array
// or object.
func withoutInitializeCommand(data []byte) ([]byte, string, error) {
	plain, err := standardJSON(data)
	if err != nil {
		return nil, "", err
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(plain, &config); err != nil {
		return nil, "", err
	}
	raw, ok := config["initializeCommand"]
	if !ok {
		return nil, "", nil
	}
	command, err := commandText(raw)
	if err != nil || command == "" {
		return nil, "", err
	}
	delete(config, "initializeCommand")
	out, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return nil, "", err
	}
	return append(out, '\n'), command, nil
}

// commandText returns a lifecycle command as text: a string as it is, an
// array or object as compact JSON. It returns "" for a command the
// devcontainer CLI skips: an empty or blank string, an empty array or
// object, or any other JSON value.
func commandText(raw json.RawMessage) (string, error) {
	var command any
	if err := json.Unmarshal(raw, &command); err != nil {
		return "", err
	}
	switch c := command.(type) {
	case string:
		return strings.TrimSpace(c), nil
	case []any:
		if len(c) == 0 {
			return "", nil
		}
	case map[string]any:
		if len(c) == 0 {
			return "", nil
		}
	default:
		return "", nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return "", err
	}
	return compact.String(), nil
}

// standardJSON returns JSON with comments as standard JSON: a leading
// byte order mark, line and block comments, and commas before a closing
// bracket or brace are removed.
func standardJSON(data []byte) ([]byte, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	out := make([]byte, 0, len(data))
	// comma is the index in out of the last comma, while only whitespace
	// and comments follow it, else -1.
	comma := -1
	for i := 0; i < len(data); i++ {
		c := data[i]
		switch {
		case c == '"':
			end := stringEnd(data, i)
			if end < 0 {
				return nil, errors.New("unterminated string")
			}
			out = append(out, data[i:end]...)
			i = end - 1
			comma = -1
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			end := bytes.IndexByte(data[i:], '\n')
			if end < 0 {
				return out, nil
			}
			i += end - 1
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			end := bytes.Index(data[i+2:], []byte("*/"))
			if end < 0 {
				return nil, errors.New("unterminated block comment")
			}
			out = append(out, ' ')
			i += end + 3
		case c == ',':
			comma = len(out)
			out = append(out, c)
		case c == '}' || c == ']':
			if comma >= 0 {
				out = append(out[:comma], out[comma+1:]...)
			}
			comma = -1
			out = append(out, c)
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			out = append(out, c)
		default:
			comma = -1
			out = append(out, c)
		}
	}
	return out, nil
}

// stringEnd returns the index after the closing quote of the JSON string
// starting at data[start], or -1 if it is not closed.
func stringEnd(data []byte, start int) int {
	for i := start + 1; i < len(data); i++ {
		switch data[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return -1
}

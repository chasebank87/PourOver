package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// DebugEnv, when set to a non-empty value, keeps gopher-lua's full error text
// (absolute paths and stack traceback) in config load errors.
const DebugEnv = "POUROVER_DEBUG"

// LuaError is a Lua syntax or runtime error from evaluating config, reduced
// to one line such as "pourover.lua:3: syntax error near 'x' (column 3)".
type LuaError struct {
	Message string // cleaned one-line message
	Raw     error  // original gopher-lua error
}

func (e *LuaError) Error() string { return e.Message }
func (e *LuaError) Unwrap() error { return e.Raw }

var (
	// `<file> line:3(column:5) near 'x':   syntax error`
	luaSyntaxNearRE = regexp.MustCompile(`(\S+) line:(\d+)\(column:(\d+)\) near (.+?):\s+(.+?)(?:\n|$)`)
	// `<file> at EOF:   syntax error`
	luaSyntaxEOFRE = regexp.MustCompile(`(\S+) at EOF:\s+(.+?)(?:\n|$)`)
	spaceRunRE     = regexp.MustCompile(`\s+`)
)

// cleanLuaError rewrites a gopher-lua error from loading the file at path into
// a *LuaError. With POUROVER_DEBUG set, the raw text is kept in the message.
func cleanLuaError(path string, err error) error {
	if err == nil {
		return nil
	}
	if os.Getenv(DebugEnv) != "" {
		return &LuaError{Message: "execute " + path + ": " + err.Error(), Raw: err}
	}
	msg := err.Error()
	var apiErr *lua.ApiError
	if errors.As(err, &apiErr) && apiErr.Object != nil {
		msg = apiErr.Object.String() // drops the stack traceback
	}
	if i := strings.Index(msg, "\nstack traceback:"); i >= 0 {
		msg = msg[:i]
	}
	msg = luaSyntaxNearRE.ReplaceAllString(msg, "$1:$2: $5 near $4 (column $3)")
	msg = luaSyntaxEOFRE.ReplaceAllString(msg, "$1: $2 at end of file")
	msg = trimConfigDir(msg, path)
	msg = strings.TrimSpace(spaceRunRE.ReplaceAllString(msg, " "))
	return &LuaError{Message: msg, Raw: err}
}

// trimConfigDir strips the config directory prefix so paths read as
// "pourover.lua" or "packages.lua".
func trimConfigDir(msg, path string) string {
	dirs := []string{filepath.Dir(path)}
	if abs, err := filepath.Abs(path); err == nil {
		dirs = append(dirs, filepath.Dir(abs))
		if real, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
			dirs = append(dirs, real)
		}
	}
	for _, d := range dirs {
		if d == "" || d == "." {
			continue
		}
		msg = strings.ReplaceAll(msg, d+string(filepath.Separator), "")
	}
	return msg
}

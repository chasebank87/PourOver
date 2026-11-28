package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	lua "github.com/yuin/gopher-lua"
)

// LoadOptions tunes Load.
type LoadOptions struct {
	// Strict turns unknown-key warnings into an *UnknownKeysError.
	Strict bool
	// Host overrides the facts exposed to Lua as pourover.host (tests,
	// previews). Nil uses DetectHostFacts.
	Host *HostFacts
}

// LoadResult is a decoded manifest plus non-fatal findings.
type LoadResult struct {
	Manifest Manifest
	// Warnings lists keys the schema does not know (likely typos). It is set
	// even when Load also returns an error, whenever the Lua ran.
	Warnings []Warning
}

// LoadManifest reads and decodes a pourover.lua file at path. Unknown-key
// warnings are dropped; use Load to see them.
func LoadManifest(path string) (Manifest, error) {
	res, err := Load(path, LoadOptions{})
	if err != nil {
		return Manifest{}, err
	}
	return res.Manifest, nil
}

// Load reads, evaluates, decodes, and validates the pourover.lua file at path.
// It does not touch Homebrew or PourOver state.
func Load(path string, opts LoadOptions) (LoadResult, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return LoadResult{}, fmt.Errorf("config file: %w", err)
	}
	return loadSource(path, src, opts)
}

// loadSource evaluates src as if it were the file at path: the chunk name and
// require() search directory come from path, but nothing is read from it.
func loadSource(path string, src []byte, opts LoadOptions) (LoadResult, error) {
	L := lua.NewState()
	defer L.Close()

	L.OpenLibs()
	if err := prependPackagePath(L, filepath.Dir(path)); err != nil {
		return LoadResult{}, err
	}
	host := opts.Host
	if host == nil {
		h := DetectHostFacts()
		host = &h
	}
	installPouroverGlobal(L, *host)

	fn, err := L.Load(bytes.NewReader(src), path)
	if err != nil {
		return LoadResult{}, cleanLuaError(path, err)
	}
	L.Push(fn)
	if err := L.PCall(0, lua.MultRet, nil); err != nil {
		return LoadResult{}, cleanLuaError(path, err)
	}

	ret := L.Get(-1)
	res := LoadResult{Warnings: collectUnknownKeys(ret)}
	manifest, err := decodeManifest(L, ret)
	if err != nil {
		return res, err
	}
	if err := Validate(&manifest); err != nil {
		return res, err
	}
	if opts.Strict && len(res.Warnings) > 0 {
		return res, &UnknownKeysError{Warnings: res.Warnings}
	}
	res.Manifest = manifest
	return res, nil
}

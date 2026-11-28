package config

import (
	"os"
	"os/user"
	"runtime"
	"strings"
	"sync"

	lua "github.com/yuin/gopher-lua"
)

// HostFacts describes the machine a config is evaluated on. It is exposed to
// Lua as the read-only table pourover.host so one config can branch per host.
type HostFacts struct {
	Hostname      string // full hostname (os.Hostname), e.g. "work-mbp.local"
	ShortHostname string // hostname up to the first dot, e.g. "work-mbp"
	Arch          string // "arm64" or "amd64"
	MacOSVersion  string // product version, e.g. "15.1"; empty if unknown
	User          string // login name of the current user
}

var (
	hostFactsOnce   sync.Once
	cachedHostFacts HostFacts
)

// DetectHostFacts returns facts about the current machine. The result is
// computed once per process.
func DetectHostFacts() HostFacts {
	hostFactsOnce.Do(func() {
		cachedHostFacts = detectHostFacts()
	})
	return cachedHostFacts
}

func detectHostFacts() HostFacts {
	h := HostFacts{Arch: runtime.GOARCH, MacOSVersion: macOSProductVersion()}
	if name, err := os.Hostname(); err == nil {
		h.Hostname = name
	}
	h.ShortHostname = shortHostname(h.Hostname)
	if u, err := user.Current(); err == nil && u.Username != "" {
		h.User = u.Username
	} else {
		h.User = os.Getenv("USER")
	}
	return h
}

func shortHostname(name string) string {
	if i := strings.IndexByte(name, '.'); i >= 0 {
		return name[:i]
	}
	return name
}

// installPouroverGlobal exposes the read-only `pourover` table (currently
// just `pourover.host`) as a global and as require("pourover").
func installPouroverGlobal(L *lua.LState, host HostFacts) {
	if host.ShortHostname == "" {
		host.ShortHostname = shortHostname(host.Hostname)
	}
	hostTbl := L.NewTable()
	hostTbl.RawSetString("hostname", lua.LString(host.Hostname))
	hostTbl.RawSetString("short_hostname", lua.LString(host.ShortHostname))
	hostTbl.RawSetString("arch", lua.LString(host.Arch))
	hostTbl.RawSetString("macos_version", lua.LString(host.MacOSVersion))
	hostTbl.RawSetString("user", lua.LString(host.User))

	root := L.NewTable()
	root.RawSetString("host", readOnlyProxy(L, hostTbl, "pourover.host"))
	pourover := readOnlyProxy(L, root, "pourover")

	L.SetGlobal("pourover", pourover)
	if loaded, ok := L.GetField(L.Get(lua.RegistryIndex), "_LOADED").(*lua.LTable); ok {
		loaded.RawSetString("pourover", pourover)
	}
}

// readOnlyProxy returns an empty table that reads through to data and raises
// a Lua error on assignment.
func readOnlyProxy(L *lua.LState, data *lua.LTable, name string) *lua.LTable {
	proxy := L.NewTable()
	mt := L.NewTable()
	mt.RawSetString("__index", data)
	mt.RawSetString("__newindex", L.NewFunction(func(L *lua.LState) int {
		L.RaiseError("%s is read-only (cannot set %q)", name, L.CheckAny(2).String())
		return 0
	}))
	mt.RawSetString("__metatable", lua.LString("read-only"))
	L.SetMetatable(proxy, mt)
	return proxy
}

package config

import (
	"fmt"
	"sort"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// Warning is a non-fatal config finding, such as a key the schema does not know.
type Warning struct {
	// Path is the dotted location of the finding (e.g. "policy.uninstal_mode").
	Path string `json:"path"`
	// Message describes the finding.
	Message string `json:"message"`
	// Suggestion is a likely intended key name, when one is close enough.
	Suggestion string `json:"suggestion,omitempty"`
}

// String renders the warning as one human-readable line.
func (w Warning) String() string {
	s := w.Path + ": " + w.Message
	if w.Suggestion != "" {
		s += fmt.Sprintf(" (did you mean %q?)", w.Suggestion)
	}
	return s
}

// UnknownKeysError is returned by Load in strict mode when the config has
// keys that are not part of the schema.
type UnknownKeysError struct {
	Warnings []Warning
}

func (e *UnknownKeysError) Error() string {
	msgs := make([]string, len(e.Warnings))
	for i, w := range e.Warnings {
		msgs[i] = w.String()
	}
	return "unknown config keys: " + strings.Join(msgs, "; ")
}

// schemaNode describes one table shape the decoder reads.
type schemaNode struct {
	// fields lists the known string keys; a nil child means a scalar (or a
	// table whose contents are not checked).
	fields map[string]*schemaNode
	// array marks a list table: positional entries are walked with elem and
	// string keys are reported as unknown.
	array bool
	elem  *schemaNode
	// anyKeys marks a map with user-chosen keys (e.g. packages.mas).
	anyKeys bool
}

func obj(fields map[string]*schemaNode) *schemaNode { return &schemaNode{fields: fields} }
func list(elem *schemaNode) *schemaNode             { return &schemaNode{array: true, elem: elem} }

var anyMap = &schemaNode{anyKeys: true}

var manifestSchema = func() *schemaNode {
	fileEntry := obj(map[string]*schemaNode{"source": nil, "target": nil})
	return obj(map[string]*schemaNode{
		"packages": obj(map[string]*schemaNode{
			"taps":     list(obj(map[string]*schemaNode{"name": nil, "trusted": nil, "url": nil})),
			"formulae": list(nil),
			"casks":    list(nil),
			"mas":      anyMap,
			"auto_update": obj(map[string]*schemaNode{
				"enable": nil, "interval": nil, "upgrade": nil,
				"greedy": nil, "cleanup": nil, "immediate": nil,
			}),
		}),
		"files": obj(map[string]*schemaNode{
			"links":     list(fileEntry),
			"managed":   list(fileEntry),
			"templates": list(fileEntry),
			"unlink":    list(nil),
		}),
		"policy": obj(map[string]*schemaNode{
			"uninstall_mode": nil, "file_replace": nil, "files_mode": nil,
		}),
		"backup": obj(map[string]*schemaNode{
			"icloud": obj(map[string]*schemaNode{"enabled": nil, "path": nil}),
			"git": obj(map[string]*schemaNode{
				"enabled": nil, "remote": nil, "auto_push": nil, "branch": nil,
			}),
		}),
		"macos": obj(map[string]*schemaNode{
			// Section names and curated keys are checked (with suggestions)
			// by the decoder and Validate, which treat them as errors.
			"defaults": anyMap,
			"security": obj(map[string]*schemaNode{
				"pam": obj(map[string]*schemaNode{
					"sudo_local": obj(map[string]*schemaNode{
						"enable": nil, "reattach": nil, "touch_id_auth": nil, "watch_id_auth": nil,
					}),
				}),
			}),
		}),
	})
}()

// collectUnknownKeys walks the returned config table against the schema and
// reports string keys the decoder would silently ignore.
func collectUnknownKeys(lv lua.LValue) []Warning {
	tbl, ok := lv.(*lua.LTable)
	if !ok {
		return nil
	}
	var out []Warning
	walkSchema(tbl, manifestSchema, "", &out)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func walkSchema(tbl *lua.LTable, node *schemaNode, path string, out *[]Warning) {
	if node == nil || node.anyKeys {
		return
	}
	tbl.ForEach(func(k, v lua.LValue) {
		switch k.Type() {
		case lua.LTNumber:
			if node.array && node.elem != nil {
				if child, ok := v.(*lua.LTable); ok {
					walkSchema(child, node.elem, fmt.Sprintf("%s[%v]", path, k), out)
				}
			}
		case lua.LTString:
			name := k.String()
			if !node.array {
				if child, known := node.fields[name]; known {
					if ct, ok := v.(*lua.LTable); ok && child != nil {
						walkSchema(ct, child, joinPath(path, name), out)
					}
					return
				}
			}
			w := Warning{Path: joinPath(path, name), Message: "unknown key"}
			if node.array {
				w.Message = "unknown key (this table is a list; use positional entries)"
			} else {
				w.Suggestion = suggestKey(name, fieldNames(node.fields))
			}
			*out = append(*out, w)
		}
	})
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func fieldNames(m map[string]*schemaNode) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// suggestKey returns the candidate closest to key when the edit distance is
// small enough to be a plausible typo, else "".
func suggestKey(key string, candidates []string) string {
	limit := 1
	switch n := len(key); {
	case n > 8:
		limit = 3
	case n > 4:
		limit = 2
	}
	best, bestDist := "", limit+1
	lower := strings.ToLower(key)
	for _, c := range candidates {
		d := editDistance(lower, strings.ToLower(c))
		if d < bestDist {
			best, bestDist = c, d
		}
	}
	if best == key {
		return ""
	}
	return best
}

// editDistance is the Levenshtein distance between a and b (byte-wise).
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// didYouMean formats a " (did you mean …?)" suffix, or "" without a match.
func didYouMean(key string, candidates []string) string {
	if s := suggestKey(key, candidates); s != "" {
		return fmt.Sprintf(" (did you mean %q?)", s)
	}
	return ""
}

// catalogSectionNames lists macos.defaults section names plus "custom".
func catalogSectionNames() []string {
	sections := Catalog()
	names := make([]string, 0, len(sections)+1)
	for _, s := range sections {
		names = append(names, s.Name)
	}
	return append(names, "custom")
}

// curatedKeyNames lists the curated keys for a macos.defaults section.
func curatedKeyNames(section string) []string {
	loadCatalog()
	keys := keysBySection[section]
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

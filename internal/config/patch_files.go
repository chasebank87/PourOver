package config

import (
	"fmt"
	"os"
	"strings"
)

// PatchFilesLinksFile replaces files.links in pourover.lua and validates the result.
func PatchFilesLinksFile(path string, links []FileLink) error {
	out, err := PrepareFilesLinksPatch(path, links)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, out)
}

// PrepareFilesLinksPatch returns pourover.lua at path with files.links
// replaced by links, after checking that the patched source loads and decodes
// to exactly links. It does not write; callers that must stage other changes
// first (import) write the result with WriteFileAtomic once those succeed.
func PrepareFilesLinksPatch(path string, links []FileLink) ([]byte, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out, err := PatchFilesLinks(string(src), links)
	if err != nil {
		return nil, err
	}
	if err := checkPatchedConfig(path, []byte(out), func(m Manifest) error {
		return verifyLinks(m.Files.Links, links)
	}); err != nil {
		return nil, err
	}
	return []byte(out), nil
}

// verifyLinks reports an error unless got is exactly want (same entries in the
// same order), which is what PatchFilesLinks writes.
func verifyLinks(got, want []FileLink) error {
	if len(got) != len(want) {
		return fmt.Errorf("files.links has %d entries after patch, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			return fmt.Errorf("files.links[%d] is {source=%q, target=%q} after patch, want {source=%q, target=%q}",
				i+1, got[i].Source, got[i].Target, want[i].Source, want[i].Target)
		}
	}
	return nil
}

// PatchFilesLinks surgically replaces the files.links array in Lua source text.
// Other files.* keys (managed, templates, unlink) and the rest of the root table
// are preserved. Creates files.links if missing.
func PatchFilesLinks(src string, links []FileLink) (string, error) {
	out, err := ensureNestedTable(src, []string{"files", "links"})
	if err != nil {
		return "", err
	}
	start, end, err := locateTable(out, []string{"files", "links"})
	if err != nil {
		return "", err
	}
	body := formatFilesLinksBody(links)
	return out[:start] + body + out[end:], nil
}

func formatFilesLinksBody(links []FileLink) string {
	if len(links) == 0 {
		return "\n    "
	}
	var b strings.Builder
	for _, link := range links {
		fmt.Fprintf(&b, "\n      { source = %q, target = %q },", link.Source, link.Target)
	}
	b.WriteString("\n    ")
	return b.String()
}

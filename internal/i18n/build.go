// Catalogue construction: embedded defaults merged with on-disk overrides.

package i18n

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// embedded holds the shipped catalogue, one file per language. The files live
// beside this source so `go:embed` can reference them (patterns may not escape
// the package directory).
//
//go:embed catalogue/*.json
var embedded embed.FS

// build produces the merged set. Split from Load so a test can build without
// touching the global pointer.
func build(dir string) (Set, error) {
	set := make(Set, LangCount)
	for _, lang := range All {
		base, err := loadEmbedded(lang)
		if err != nil {
			return nil, err
		}
		set[lang] = base
	}

	if dir == "" {
		return set, nil
	}

	for _, lang := range All {
		path := filepath.Join(dir, string(lang)+".json")
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("i18n: %s: %w", path, err)
		}
		var over Catalogue
		if err := json.Unmarshal(raw, &over); err != nil {
			return nil, fmt.Errorf("i18n: %s: %w", path, err)
		}
		// Overriding an unknown key is almost always a typo in the key name,
		// and silently ignoring it would leave the operator staring at a UI
		// that never changed. Report it instead.
		var unknown []string
		for k := range over {
			if _, ok := set[lang][k]; !ok {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, fmt.Errorf("i18n: %s: unknown keys: %s", path, strings.Join(unknown, ", "))
		}
		for k, v := range over {
			set[lang][k] = v
		}
	}
	return set, nil
}

func loadEmbedded(lang Lang) (Catalogue, error) {
	raw, err := embedded.ReadFile("catalogue/" + string(lang) + ".json")
	if err != nil {
		return nil, fmt.Errorf("i18n: embedded %s: %w", lang, err)
	}
	var c Catalogue
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("i18n: embedded %s: %w", lang, err)
	}
	return c, nil
}

// base64String is a thin wrapper so i18n.go stays readable at the call site.
func base64String(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

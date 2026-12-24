// Package arch checks the borders between the modules. It holds no code of the application.
package arch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strings"
)

const root = "github.com/MAJIIDMN/everything-microservices/"

// mayCall lists which module may call which other one, always through its package public. All
// other news travels as events. The table is section 2 of docs/DESIGN.md.
var mayCall = map[string][]string{
	"ordering": {"catalog", "payments"},
	"learning": {"catalog"},
}

// Inside of a module the packages build on each other in this order.
var below = map[string][]string{
	"api":      {"domain", "public"},
	"domain":   {"store", "public", "provider"},
	"store":    {},
	"public":   {},
	"provider": {}, // only payments has this one and the next
	"client":   {"public"},
}

// Imports returns what each package under dir imports, its tests included.
func Imports(dir string) (map[string][]string, error) {
	command := exec.Command("go", "list", "-json=ImportPath,Imports,TestImports,XTestImports", "./...")
	command.Dir = dir
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	imports := map[string][]string{}
	for decoder := json.NewDecoder(strings.NewReader(string(output))); ; {
		var found struct {
			ImportPath                         string
			Imports, TestImports, XTestImports []string
		}
		if err := decoder.Decode(&found); errors.Is(err, io.EOF) {
			return imports, nil
		} else if err != nil {
			return nil, err
		}
		imports[found.ImportPath] = slices.Concat(found.Imports, found.TestImports, found.XTestImports)
	}
}

// Violations returns one line for each import that crosses a border.
func Violations(imports map[string][]string) []string {
	var violations []string
	for _, from := range slices.Sorted(maps.Keys(imports)) {
		for _, to := range slices.Compact(slices.Sorted(slices.Values(imports[from]))) {
			if reason := refuse(from, to); reason != "" {
				violations = append(violations, fmt.Sprintf("%s imports %s: %s",
					strings.TrimPrefix(from, root), strings.TrimPrefix(to, root), reason))
			}
		}
	}
	return violations
}

// refuse says why an import is not allowed, or "".
func refuse(from, to string) string {
	fromModule, fromLayer := split(from)
	toModule, toLayer := split(to)
	switch {
	case fromModule == "" && toModule == "":
		return ""
	case fromModule == "":
		// These put the application together or look at it from outside.
		if strings.HasPrefix(from, root+"internal/app") || strings.HasPrefix(from, root+"cmd/") {
			return ""
		}
		return "shared code does not know the modules"
	case toModule == "":
		if to == root+"internal/app" {
			return "a module does not know the application around it"
		}
		return ""
	case fromModule == toModule:
		if fromLayer != toLayer && !slices.Contains(below[fromLayer], toLayer) {
			return "wrong direction inside of a module"
		}
		return ""
	case toLayer != "public":
		return "only the package public of another module may be used"
	case !slices.Contains(mayCall[fromModule], toModule):
		return fmt.Sprintf("%s may not call %s, use an event", fromModule, toModule)
	}
	return ""
}

// split turns the path of ".../internal/modules/catalog/store" into "catalog" and "store". A
// package outside of the modules has neither.
func split(path string) (module, layer string) {
	rest, ok := strings.CutPrefix(path, root+"internal/modules/")
	if !ok {
		return "", ""
	}
	module, layer, _ = strings.Cut(rest, "/")
	return module, layer
}

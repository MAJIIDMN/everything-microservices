package arch

import (
	"slices"
	"strings"
	"testing"
)

func TestModulesOnlyImportWhatTheyMay(t *testing.T) {
	imports, err := Imports("../..")
	if err != nil {
		t.Fatal(err)
	}
	modules := map[string]bool{}
	for path := range imports {
		if module, _ := split(path); module != "" {
			modules[module] = true
		}
	}
	if len(modules) != 6 {
		t.Errorf("found %d modules, want 6: %v", len(modules), modules)
	}
	for _, violation := range Violations(imports) {
		t.Error(violation)
	}
}

// The files in testdata are a small Go module with one forbidden import.
func TestAPlantedImportIsReported(t *testing.T) {
	imports, err := Imports("testdata/planted")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"internal/modules/learning/domain imports internal/modules/catalog/store: " +
		"only the package public of another module may be used"}
	if got := Violations(imports); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTheRule(t *testing.T) {
	const module = "internal/modules/"
	for _, test := range []struct {
		from, to string
		reason   string // "" when the import is fine
	}{
		{module + "ordering/domain", module + "catalog/public", ""},
		{module + "ordering/domain", module + "payments/public", ""},
		{module + "learning/domain", module + "catalog/public", ""},
		{module + "ordering/domain", module + "ordering/store", ""},
		{module + "ordering/api", "internal/httpapi", ""},
		{"internal/app", module + "ordering/domain", ""},
		{"cmd/market", module + "ordering/domain", ""},
		{module + "payments/domain", module + "ordering/public", "use an event"},
		{module + "ordering/domain", module + "learning/public", "use an event"},
		{module + "ordering/domain", module + "payments/provider", "only the package public"},
		{module + "ordering/store", module + "ordering/domain", "wrong direction"},
		{module + "ordering/api", module + "ordering/store", "wrong direction"},
		{module + "ordering/public", module + "ordering/domain", "wrong direction"},
		{module + "ordering/domain", "internal/app", "does not know the application"},
		{"internal/messaging", module + "ordering/public", "does not know the modules"},
	} {
		got := refuse(root+test.from, root+test.to)
		if (got == "") != (test.reason == "") || !strings.Contains(got, test.reason) {
			t.Errorf("%s imports %s: got %q, want %q", test.from, test.to, got, test.reason)
		}
	}
}

// A service is built without the other modules, also without those that somebody else imports for it.
func TestAServiceKnowsNoOtherModule(t *testing.T) {
	imports, err := Imports("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, own := range []string{"payments", "recommendations"} {
		checkService(t, imports, own)
	}
}

func checkService(t *testing.T, imports map[string][]string, own string) {
	t.Helper()
	seen := map[string]bool{}
	var visit func(path string)
	visit = func(path string) {
		if seen[path] || !strings.HasPrefix(path, root) {
			return
		}
		seen[path] = true
		if module, _ := split(path); module != "" && module != own || path == root+"internal/app" {
			t.Errorf("the %s service contains %s", own, strings.TrimPrefix(path, root))
		}
		for _, next := range imports[path] {
			visit(next)
		}
	}
	visit(root + "cmd/" + own)
	if !seen[root+"internal/modules/"+own+"/domain"] {
		t.Errorf("the walk did not reach the module %s", own)
	}
}

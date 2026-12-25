package deploy

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// `go test -run` is content when a name fits no test of the package. So a test that gets another name, or
// moves to another package, would leave its target green and empty.
func TestEveryTestThatTheMakefileNamesExists(t *testing.T) {
	content, err := os.ReadFile("../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	makefile := string(content)
	for _, group := range regexp.MustCompile(`(?m)^(\w+) = (Test.*)$`).FindAllStringSubmatch(makefile, -1) {
		makefile = strings.ReplaceAll(makefile, "$("+group[1]+")", group[2])
	}
	checked := 0
	for _, run := range regexp.MustCompile(`go test .*-(?:run|skip) '?(Test[^\s']+)'?.* \./(\S+)`).FindAllStringSubmatch(makefile, -1) {
		files, err := filepath.Glob("../" + run[2] + "/*_test.go")
		if err != nil {
			t.Fatal(err)
		}
		var tests strings.Builder
		for _, file := range files {
			content, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			tests.Write(content)
		}
		for _, name := range strings.Split(run[1], "|") {
			checked++
			if !strings.Contains(tests.String(), "\nfunc "+name) {
				t.Errorf("the Makefile names %s, and no test in %s begins like that", name, run[2])
			}
		}
	}
	if named := len(regexp.MustCompile(`\bTest[A-Z]\w+`).FindAllString(string(content), -1)); checked < named {
		t.Errorf("the Makefile names %d tests, and only %d were looked for", named, checked)
	}
}

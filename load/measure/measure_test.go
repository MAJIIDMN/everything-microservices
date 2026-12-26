package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func protocol(t *testing.T, name string) Protocol {
	t.Helper()
	p, err := loadProtocol("../" + name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEveryRepeatIsCompleteAndMixed(t *testing.T) {
	runs := protocol(t, "protocol.json").Runs()
	names := map[string]bool{}
	for _, r := range runs {
		names[r.Name()] = true
	}
	// Per repeat: L1, L2, L3 and L7 in 3 stages, 12 containers to stop, L5 and L6. And L8 once per stage.
	if want := 5*(4*3+12+2) + 3; len(runs) != want || len(names) != want {
		t.Errorf("%d runs with %d names, want %d", len(runs), len(names), want)
	}
	if !slices.IsSortedFunc(runs, func(a, b Run) int { return a.Repeat - b.Repeat }) {
		t.Error("a repeat begins before the one in front of it has ended")
	}
	again := protocol(t, "protocol.json").Runs()
	if fmt.Sprint(runs) != fmt.Sprint(again) {
		t.Error("after a stop the order would be another one")
	}
	inARow := 0
	for i := 1; i < len(runs); i++ {
		if runs[i].Stage == runs[i-1].Stage {
			inARow++
		}
	}
	if inARow > len(runs)*3/4 {
		t.Errorf("%d of %d runs follow one of the same stage", inARow, len(runs))
	}
}

func TestTheNightFitsAndMeasuresTheSame(t *testing.T) {
	full, night := protocol(t, "protocol.json"), protocol(t, "protocol-night.json")
	var total time.Duration
	kinds := map[string]bool{}
	for _, r := range night.Runs() {
		total += night.Takes(r)
		kinds[fmt.Sprint(r.ID, r.Stage, r.Target)] = true
	}
	if total > 6*time.Hour {
		t.Errorf("the night takes %s", total)
	}
	for _, r := range full.Runs() {
		if !kinds[fmt.Sprint(r.ID, r.Stage, r.Target)] {
			t.Errorf("the night leaves out %s", r.Name())
		}
	}
}

func TestAStoppedNightGoesOn(t *testing.T) {
	runs := protocol(t, "protocol.json").Runs()
	left := open(runs, func(r Run) bool { return r.Repeat == 1 })
	if len(left) == 0 || left[0].Repeat != 2 || len(left)+len(slices.DeleteFunc(slices.Clone(runs), func(r Run) bool { return r.Repeat != 1 })) != len(runs) {
		t.Errorf("%d of %d runs are left", len(left), len(runs))
	}
}

func TestARunHasToSellWhatItSays(t *testing.T) {
	done, stuck, failed := order{Completed: true}, order{Moving: true}, order{}
	givenUp := order{GivenUp: true} // payments was away when it was asked, and has never heard of it. The learner can pay again
	const yes, unanswered = true, false
	for _, test := range []struct {
		name    string
		outage  time.Duration
		orders  map[string]order
		asked   payments
		problem string
	}{
		{"all is well", 0, map[string]order{"a": done, "b": done}, payments{"a": yes, "b": yes}, ""},
		{"only status codes", 0, nil, nil, "nobody has bought"},
		{"a lost order", 0, map[string]order{"a": done, "b": failed}, payments{"a": yes, "b": yes}, "1 of their orders are not completed"},
		{"an order that is not even there", 0, map[string]order{"a": done}, payments{"a": yes, "b": yes}, "1 of their orders are not completed"},
		{"an order that is stuck is not lost", 0, map[string]order{"a": done, "b": stuck}, payments{"a": yes, "b": yes}, ""},
		{"an order that nobody paid for", 0, map[string]order{"a": done, "b": done}, payments{"a": yes}, "nobody asked to pay for 1 of them"},
		{"k6 broke off, and the shop sold it", 0, map[string]order{"a": done, "b": done}, payments{"a": yes, "b": unanswered}, ""},
		{"k6 broke off, and the shop did not sell it", 0, map[string]order{"a": done, "b": failed}, payments{"a": yes, "b": unanswered}, ""},
		{"one broken off does not make up for a lost one", 0, map[string]order{"a": failed, "b": done}, payments{"a": yes, "b": unanswered}, "1 of their orders are not completed"},
		{"given up in an outage", time.Minute, map[string]order{"a": done, "b": givenUp}, payments{"a": yes, "b": yes}, ""},
		{"given up in a shop that works", 0, map[string]order{"a": done, "b": givenUp}, payments{"a": yes, "b": yes}, "1 of their orders are not completed"},
		{"one more is gone in an outage", time.Minute, map[string]order{"a": done, "b": givenUp, "c": failed}, payments{"a": yes, "b": yes, "c": yes}, "1 of their orders are not completed"},
	} {
		var orders []order
		for id, o := range test.orders {
			o.ID = id
			orders = append(orders, o)
		}
		r := Result{Test: "L2", Settings: Test{Outage: Duration(test.outage)}, Measures: map[string]float64{}}
		r.judge(orders, test.asked)
		got := strings.Join(r.Problems, "; ")
		if (got == "") != (test.problem == "") || !strings.Contains(got, test.problem) {
			t.Errorf("%s: got %q, want %q", test.name, got, test.problem)
		}
	}
}

func TestK6NamesThePayments(t *testing.T) {
	const first, second = "019b5a3e-0000-7000-8000-000000000001", "019b5a3e-0000-7000-8000-000000000002"
	asked := payments{}
	for _, line := range []string{"payment asked " + first, "payment asked " + second, "payment accepted " + first} {
		if !asked.read(`time="2026-12-26T01:00:00Z" level=info msg="` + line + `" source=console`) {
			t.Errorf("%q was not read", line)
		}
	}
	if asked.read(`time="2026-12-26T01:00:00Z" level=info msg=started source=console`) {
		t.Error("the start is no payment")
	}
	if want := (payments{first: true, second: false}); !maps.Equal(asked, want) {
		t.Errorf("got %v, want %v", asked, want)
	}
}

func TestTheHighestRateHeld(t *testing.T) {
	test := Test{Rate: 40, Steps: 4, Measure: Duration(40 * time.Second)} // 8 seconds of each step count
	good := func() map[string]float64 {
		measures := map[string]float64{}
		for _, rate := range []int{40, 50, 63, 78} {
			measures[fmt.Sprintf("step_%d_visits.count", rate)] = float64(rate * 8)
			measures[fmt.Sprintf("step_%d_ms.p(95)", rate)] = 100
		}
		return measures
	}
	for _, c := range []struct {
		name, measure string
		value, want   float64
	}{
		{"nothing breaks", "", 0, 78},
		{"slow", "step_63_ms.p(95)", 501, 50},
		{"errors", "step_50_failed.rate", 0.02, 40},
		{"visitors that were not served", "step_78_visits.count", 300, 63},
		{"not even the first", "step_40_ms.p(95)", 900, 0},
	} {
		measures := good()
		measures[c.measure] = c.value
		if got := held(measures, test); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// The results in testdata are invented.
func TestTheReport(t *testing.T) {
	target := filepath.Join(t.TempDir(), "report.md")
	report := func(folder string) string {
		p := protocol(t, "protocol.json")
		p.Stage3 = "abc" // of testdata
		if err := writeReport(p, folder, target); err != nil {
			t.Fatal(err)
		}
		text, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	text := report("testdata")
	for _, line := range []string{
		"| Browse, p95 | 30 ms (10 to 50) | TBD | TBD |", // of two repeats. The third one had a problem
		"| Highest rate held | TBD | 120 visitors/s | TBD |",
		"| Checkout, failed | none | none | 12.5 % |", // without payments
		"| Checkout, recovery | none | none | 3 s |",
		"| Browse, recovery | none | none | 0 s |",
		"4 of 133 runs are in the tables, and 2 were refused",
		"| Stage 1 | `abc` |", // from the results
		"| Stage 3 | `abc` |",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("the report has no %q", line)
		}
	}
	if strings.Contains(text, "999") {
		t.Error("a dry run or a run with a problem is in the report")
	}
	if empty := report(t.TempDir()); !strings.Contains(empty, "| Stage 1 | the tag `stage-1-monolith` |") || !strings.Contains(empty, "measured at the end, on all three stages") || strings.Contains(empty, " ms (") {
		t.Error("a report without results has numbers or no reason")
	}
}

func TestResultsOfAnotherCommitAreNotMixed(t *testing.T) {
	now := protocol(t, "protocol.json")
	other := strings.Repeat("a", 40)
	for _, c := range []struct {
		name    string
		results []Result
		problem string
	}{
		{"the commit of the protocol", []Result{{Stage: 3, Version: Version{now.Stage3, "s"}}, {Stage: 3, Version: Version{now.Stage3, "s"}}}, ""},
		{"stage 3 of another commit", []Result{{Stage: 3, Version: Version{other, "s"}}}, "come from commit " + other},
		{"a tag that has moved", []Result{{Stage: 1, Version: Version{"old", "s"}}, {Stage: 1, Version: Version{"new", "s"}}}, "come from different code"},
		{"other rows", []Result{{Stage: 3, Version: Version{now.Stage3, "s"}}, {Stage: 3, Version: Version{now.Stage3, "t"}}}, "come from different code"},
		{"a run with a problem is in no table", []Result{{Stage: 3, Version: Version{other, "s"}, Problems: []string{"slow"}}}, ""},
	} {
		folder := t.TempDir()
		for i, result := range c.results {
			if err := save(filepath.Join(folder, fmt.Sprintf("%d.json", i)), result); err != nil {
				t.Fatal(err)
			}
		}
		err := writeReport(now, folder, filepath.Join(folder, "report.md"))
		if (err == nil) != (c.problem == "") || err != nil && !strings.Contains(err.Error(), c.problem) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.problem)
		}
	}
}

func TestARunCountsForItsCommitOnly(t *testing.T) {
	r := protocol(t, "protocol.json").Runs()[0]
	version := Version{"this", "seed"}
	good := Result{Version: version, Settings: r.Test}
	for name, change := range map[string]func(*Result){
		"another commit": func(r *Result) { r.Commit = "that" },
		"other rows":     func(r *Result) { r.Seed = "other" },
		"other settings": func(r *Result) { r.Settings.Rate++ },
		"a problem":      func(r *Result) { r.Problems = []string{"slow"} },
	} {
		result := good
		if !result.countsFor(r, version) {
			t.Fatal("a good result does not count")
		}
		if change(&result); result.countsFor(r, version) {
			t.Errorf("%s: the run would not be repeated", name)
		}
	}
}

func TestADryRunLeavesNoResults(t *testing.T) {
	t.Chdir("../..")
	if err := run(t.Context(), []string{"run", "-protocol", "load/protocol-dry.json"}); err == nil {
		t.Error("a dry run may write into load/results")
	}
}

// Main goes on. Stage 3 is one commit of it, and every protocol has to mean the same one.
func TestTheProtocolsFixTheCommitOfStage3(t *testing.T) {
	want := protocol(t, "protocol.json").Stage3
	for _, name := range []string{"protocol-night.json", "protocol-dry.json"} {
		if got := protocol(t, name).Stage3; got != want {
			t.Errorf("%s measures %s, and protocol.json %s", name, got, want)
		}
	}
	for _, moves := range []string{"", "main", "HEAD", "stage-3-microservices", want[:12]} {
		file := filepath.Join(t.TempDir(), "protocol.json")
		if err := os.WriteFile(file, fmt.Appendf(nil, `{"stage3": %q}`, moves), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadProtocol(file); err == nil {
			t.Errorf("%q can mean another commit tomorrow", moves)
		}
	}
}

func TestTheSourceOfAStageIsItsCommit(t *testing.T) {
	script, err := filepath.Abs("../../scripts/source.sh")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	bin := t.TempDir() // this test needs no frontend
	if err := os.WriteFile(filepath.Join(bin, "pnpm"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	must := func(name string, args ...string) string {
		t.Helper()
		output, err := command(t.Context(), os.Environ(), name, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(output)
	}
	must("git", "init", "--quiet")
	must("mkdir", "scripts", "deploy")
	must("cp", script, "scripts/")
	must("touch", "deploy/Dockerfile", ".dockerignore")
	var commits []string
	for _, text := range []string{"first", "second"} {
		if err := os.WriteFile("shop", []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		must("git", "add", ".")
		must("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--message", text)
		if text == "first" {
			must("git", "tag", "stage-1-monolith")
			must("git", "tag", "stage-3-microservices")
		}
		commits = append(commits, must("git", "rev-parse", "HEAD"))
	}
	for _, c := range []struct {
		args []string
		want string
	}{{[]string{"1"}, "first"}, {[]string{"3", commits[1]}, "second"}, {[]string{"3", commits[0]}, "first"}, {[]string{"3", commits[1]}, "second"}} {
		if got := read(filepath.Join(must("scripts/source.sh", c.args...), "shop")); got != c.want {
			t.Errorf("source.sh %v gives the %s commit, want the %s", c.args, got, c.want)
		}
	}
	if _, err := command(t.Context(), os.Environ(), "scripts/source.sh", "3"); err == nil {
		t.Error("stage 3 without a commit is whatever somebody guesses")
	}
}

// What main changes in deploy/ later must not reach a measurement.
func TestStage3BringsItsOwnContainers(t *testing.T) {
	t.Chdir(t.TempDir())
	bin := t.TempDir() // a docker that only says which files it is asked to use
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\necho \"$3 $STAGE_SOURCE\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	shop, err := newShop(3)
	if err != nil {
		t.Fatal(err)
	}
	got, err := shop.compose(t.Context(), "up")
	if err != nil {
		t.Fatal(err)
	}
	here, _ := os.Getwd()
	if want := ".stages/3/deploy/compose.stage3.yaml " + here + "/.stages/3\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Somebody removes the volumes, and the file still says that the seeds are made.
func TestASeedWithoutDataIsMadeAgain(t *testing.T) {
	bin := t.TempDir() // a docker that finds one of the volumes of stage 3 empty, and those of the others full
	script := "#!/bin/sh\ncase \"$*\" in *everything-ms-seed-3-nats:*) echo everything-ms-seed-3-nats;; esac\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	path := filepath.Join(t.TempDir(), "seeds.json")
	if err := os.WriteFile(path, []byte(`{"1": "one", "2": "old", "3": "three"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var again []string
	var fails error
	makes := func(stage string) func(context.Context) error {
		return func(context.Context) error {
			again = append(again, stage)
			return fails
		}
	}
	seeds := []seed{{"1", "one", []string{"1"}, makes("1")}, {"2", "two", []string{"2"}, makes("2")}, {"3", "three", []string{"3-core", "3"}, makes("3")}}
	made, err := makeSeeds(t.Context(), path, seeds)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"2", "3"}; !slices.Equal(again, want) {
		t.Errorf("made the seeds of stages %v, want %v: one is from other code, and one has lost its data", again, want)
	}
	if want := map[string]string{"1": "one", "2": "two", "3": "three"}; !maps.Equal(made, want) {
		t.Errorf("remembers %v, want %v", made, want)
	}

	// Half a seed is not empty. So nothing may remember it.
	fails = errors.New("stopped")
	if _, err := makeSeeds(t.Context(), path, seeds); !errors.Is(err, fails) {
		t.Errorf("got %v, want %v", err, fails)
	}
	if text := read(path); strings.Contains(text, "three") || !strings.Contains(text, "two") {
		t.Errorf("after a stop in stage 3 the file says %s", text)
	}
}

func TestTheMemoryThatDockerTells(t *testing.T) {
	for text, want := range map[string]float64{"12.5MiB / 1GiB\n": 12.5, "1.5GiB / 3GiB": 1536, "512KiB / 1GiB": 0.5} {
		if got, err := megabytes(text); err != nil || got != want {
			t.Errorf("%q: got %v and %v, want %v", text, got, err, want)
		}
	}
	if _, err := megabytes("--"); err == nil {
		t.Error("a container that is gone has no memory")
	}
}

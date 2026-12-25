package main

import (
	"fmt"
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
	for _, test := range []struct {
		name           string
		accepted, sold int
		moving, failed int
		problem        string
	}{
		{"all is well", 10, 10, 0, 0, ""},
		{"only status codes", 0, 0, 0, 0, "nobody has bought"},
		{"a lost order", 10, 9, 0, 0, "only 9 orders"},
		{"an order that is stuck is not lost", 10, 9, 1, 0, ""},
		{"an order that nobody paid for", 10, 11, 0, 0, "only 10 payments"},
		{"an answer that got lost", 10, 11, 0, 3, ""},
	} {
		r := Result{Test: "L4", Measures: map[string]float64{"payments_accepted.count": float64(test.accepted), "checkout_failed.passes": float64(test.failed), "checkout_failed.fails": 100}}
		r.judge(counts{completed: 200000}, counts{completed: 200000 + test.sold, moving: test.moving})
		got := strings.Join(r.Problems, "; ")
		if (got == "") != (test.problem == "") || !strings.Contains(got, test.problem) {
			t.Errorf("%s: got %q, want %q", test.name, got, test.problem)
		}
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
		if err := writeReport(protocol(t, "protocol.json"), folder, target); err != nil {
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
	} {
		if !strings.Contains(text, line) {
			t.Errorf("the report has no %q", line)
		}
	}
	if strings.Contains(text, "999") {
		t.Error("a dry run or a run with a problem is in the report")
	}
	if empty := report(t.TempDir()); !strings.Contains(empty, "measured at the end, on all three stages") || strings.Contains(empty, " ms (") {
		t.Error("a report without results has numbers or no reason")
	}
}

func TestResultsOfDifferentCodeAreNotMixed(t *testing.T) {
	folder := t.TempDir()
	for i, code := range []string{"old", "new"} {
		if err := save(filepath.Join(folder, fmt.Sprintf("%d.json", i)), Result{Test: "L1", Stage: 3, Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeReport(Protocol{}, folder, filepath.Join(folder, "report.md")); err == nil || !strings.Contains(err.Error(), "different code") {
		t.Errorf("got %v", err)
	}
}

func TestADryRunLeavesNoResults(t *testing.T) {
	t.Chdir("../..")
	if err := run(t.Context(), []string{"run", "-protocol", "load/protocol-dry.json"}); err == nil {
		t.Error("a dry run may write into load/results")
	}
}

// Main goes on after the tags. What it changes in deploy/ must not reach a measurement.
func TestStage3RunsAsItWasTagged(t *testing.T) {
	script, err := os.ReadFile("../../scripts/source.sh")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(script), "ref=HEAD") {
		t.Error("without its tag, stage 3 would be whatever main holds")
	}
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

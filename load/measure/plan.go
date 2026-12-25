package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// Duration reads "60s" from JSON.
type Duration time.Duration

func (d *Duration) UnmarshalJSON(text []byte) error {
	var written string
	if err := json.Unmarshal(text, &written); err != nil {
		return err
	}
	parsed, err := time.ParseDuration(written)
	*d = Duration(parsed)
	return err
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// Protocol says what is measured, how long and how often.
type Protocol struct {
	Name   string `json:"-"`
	Dry    bool   `json:"dry"`    // proves that the tools work. Its numbers are no results
	Seed   uint64 `json:"seed"`   // of the order of the runs
	Stage3 string `json:"stage3"` // the commit that is measured as stage 3. The other stages are their tags
	WarmUp Duration
	Rest   Duration // before L7 looks at the memory
	Tests  []Test
}

// Test is one line of the protocol.
type Test struct {
	ID      string   `json:"id"`
	Stages  []int    `json:"stages"`
	Repeats int      `json:"repeats"`
	Measure Duration `json:"measure"`
	Rate    int      `json:"rate"`   // visitors per second, at the start for L2
	Steps   int      `json:"steps"`  // of L2
	People  int      `json:"people"` // who are signed in, and so the most visitors at the same moment
	After   Duration `json:"after"`  // of the measurement, something happens to the shop
	Outage  Duration `json:"outage"`
}

// Run is one measurement of one stage.
type Run struct {
	Test
	Stage  int
	Target string // the container that L4 stops
	Repeat int
}

func (r Run) Name() string {
	name := fmt.Sprintf("%s-stage%d", r.ID, r.Stage)
	if r.Target != "" {
		name += "-" + r.Target
	}
	return fmt.Sprintf("%s-r%d", name, r.Repeat)
}

// containers are those that a request needs. L4 stops each of them once per repeat. The shop has one more,
// `cores`, which counts at rest. Without it the gateway keeps its last list of the cores.
func containers(stage int) []string {
	if stage < 3 {
		return []string{"market", "db"}
	}
	return []string{"gateway", "core", "payments", "recommendations", "nats", "core-db", "payments-db", "recommendations-db"}
}

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func loadProtocol(path string) (Protocol, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return Protocol{}, err
	}
	p := Protocol{Name: filepath.Base(path)}
	if err := json.Unmarshal(content, &p); err != nil {
		return p, fmt.Errorf("%s: %w", path, err)
	}
	if !fullCommit.MatchString(p.Stage3) {
		return p, fmt.Errorf("%s: stage3 is %q and not a full commit. A branch or a tag could move between two runs", path, p.Stage3)
	}
	return p, nil
}

// Runs returns all runs in their order. Each repeat holds every test of every stage once, mixed. So a
// laptop that gets warmer or slower does not hurt one stage more than the others, and after a night
// that ended early the finished repeats are still complete.
func (p Protocol) Runs() []Run {
	repeats := 0
	for _, test := range p.Tests {
		repeats = max(repeats, test.Repeats)
	}
	chance := rand.New(rand.NewPCG(p.Seed, 0))
	var all []Run
	for repeat := 1; repeat <= repeats; repeat++ {
		var block []Run
		for _, test := range p.Tests {
			if repeat > test.Repeats {
				continue
			}
			for _, stage := range test.Stages {
				targets := []string{""}
				if test.ID == "L4" {
					targets = containers(stage)
				}
				for _, target := range targets {
					block = append(block, Run{Test: test, Stage: stage, Target: target, Repeat: repeat})
				}
			}
		}
		chance.Shuffle(len(block), func(i, j int) { block[i], block[j] = block[j], block[i] })
		all = append(all, block...)
	}
	return all
}

// Around every measurement: the old data comes back, the stage starts, people sign in, the last orders
// end and the audit runs. That was the time on the laptop of the dry run, rounded up.
const around = 75 * time.Second

// Takes is how long a run needs.
func (p Protocol) Takes(r Run) time.Duration {
	switch r.ID {
	case "L7":
		return time.Duration(p.Rest) + 45*time.Second
	case "L8":
		return 3 * time.Minute
	}
	return time.Duration(p.WarmUp) + time.Duration(r.Measure) + around
}

// Print shows what will run and how long it takes.
func (p Protocol) Print(runs []Run) {
	fmt.Printf("Stages 1 and 2 from their tags, stage 3 from %s\n", p.Stage3)
	var total time.Duration
	tests := map[string]time.Duration{}
	numbers := map[string]int{}
	for _, run := range runs {
		total += p.Takes(run)
		tests[run.ID] += p.Takes(run)
		numbers[run.ID]++
	}
	for _, test := range p.Tests {
		if numbers[test.ID] > 0 {
			fmt.Printf("%s  %3d runs  %s\n", test.ID, numbers[test.ID], clock(tests[test.ID]))
		}
	}
	fmt.Printf("    %3d runs  %s in all, until about %s\n", len(runs), clock(total), time.Now().Add(total).Format("Monday 15:04"))
	if limit := 6 * time.Hour; total > limit {
		fmt.Printf("That is more than a night. load/protocol-night.json fits into %s, see load/README.md.\n", clock(limit))
	}
}

func clock(d time.Duration) string {
	return fmt.Sprintf("%2d h %02d min", int(d.Hours()), int(d.Minutes())%60)
}

// open leaves out the runs that have a valid result already.
func open(runs []Run, done func(Run) bool) []Run {
	return slices.DeleteFunc(slices.Clone(runs), done)
}

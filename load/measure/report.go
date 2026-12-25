package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

//go:embed comparison.md
var page string

const notMeasured = "TBD"

// row is one line of a table: a number of one test, for each stage.
type row struct {
	title, test, target, measure, unit string
	none                               []int // stages that do not have this at all
}

// table has one column for each stage.
type table struct {
	title, note string
	rows        []row
}

var tables = append([]table{
	{"L1. Mixed traffic", "80 % browse, 15 % use the cart, 5 % buy, at the same fixed rate in every stage.", slices.Concat(
		latency("L1", "browse"), latency("L1", "recommendations"), latency("L1", "cart"), latency("L1", "checkout"))},
	{"L2. Saturation", "The rate rises by a quarter with each step. Held means a p95 of 500 ms or less, 1 % errors or less, and every visitor served.",
		[]row{{title: "Highest rate held", test: "L2", measure: "held_rate", unit: "visitors/s"}}},
	{"L3. Checkout", "From the click on pay until the page shows the course. The provider takes 200 ms of it in every stage, and the page asks every 50 ms.", []row{
		{title: "p50", test: "L3", measure: "completion_ms.med", unit: "ms"},
		{title: "p95", test: "L3", measure: "completion_ms.p(95)", unit: "ms"},
		{title: "p99", test: "L3", measure: "completion_ms.p(99)", unit: "ms"}}},
}, append(outages(),
	table{"L5. Cut-over during traffic", "Payments and then recommendations move into their services while visitors shop. The audit of each run found no lost and no double order, or the run would not count.", []row{
		{title: "Failed requests, checkout", test: "L5", measure: "checkout_failed.rate", unit: "%", none: []int{1, 2}},
		{title: "Failed requests, browse", test: "L5", measure: "browse_failed.rate", unit: "%", none: []int{1, 2}},
		{title: "Failed requests, recommendations", test: "L5", measure: "recommendations_failed.rate", unit: "%", none: []int{1, 2}},
		{title: "Time to move payments", test: "L5", measure: "cutover_payments_s", unit: "s", none: []int{1, 2}},
		{title: "Time to copy and move recommendations", test: "L5", measure: "cutover_recommendations_s", unit: "s", none: []int{1, 2}}}},
	table{"L6. Restart of the broker during traffic", "", []row{
		{title: "Longest wait of an event", test: "L6", measure: "outbox_age_s", unit: "s", none: []int{1, 2}},
		{title: "Orders that stay stuck", test: "L6", measure: "stuck_orders", none: []int{1, 2}},
		{title: "Failed requests, checkout", test: "L6", measure: "checkout_failed.rate", unit: "%", none: []int{1, 2}}}},
	table{"L7. At rest", "Without visitors, with all rows of the seed. Only the containers that serve the shop.", []row{
		{title: "Containers", test: "L7", measure: "containers"},
		{title: "Memory", test: "L7", measure: "memory_mb", unit: "MB"},
		{title: "Images", test: "L7", measure: "images_mb", unit: "MB"},
		{title: "Start until ready", test: "L7", measure: "start_s", unit: "s"}}},
	table{"L8. Change one rule of payments", "The report of the provider may be 4 minutes old and not 5. In stage 3 the core keeps its old copy of the module, which does nothing there.", []row{
		{title: "Files to change", test: "L8", measure: "files"},
		{title: "Build", test: "L8", measure: "build_s", unit: "s"},
		{title: "Deploy until healthy", test: "L8", measure: "deploy_s", unit: "s"},
		{title: "Containers to restart", test: "L8", measure: "restarted"}}},
)...)

func latency(test, flow string) []row {
	return []row{
		{title: flow + ", p50", test: test, measure: flow + "_ms.med", unit: "ms"},
		{title: flow + ", p95", test: test, measure: flow + "_ms.p(95)", unit: "ms"},
		{title: flow + ", p99", test: test, measure: flow + "_ms.p(99)", unit: "ms"},
		{title: flow + ", failed", test: test, measure: flow + "_failed.rate", unit: "%"},
	}
}

// outages is one table for each container that a stage can lose.
func outages() (all []table) {
	for _, lost := range []struct {
		title   string
		targets map[int]string
	}{
		{"the program, or the core", map[int]string{1: "market", 2: "market", 3: "core"}},
		{"the database, or that of the core", map[int]string{1: "db", 2: "db", 3: "core-db"}},
		{"the gateway", map[int]string{3: "gateway"}},
		{"payments", map[int]string{3: "payments"}},
		{"the database of payments", map[int]string{3: "payments-db"}},
		{"recommendations", map[int]string{3: "recommendations"}},
		{"the database of recommendations", map[int]string{3: "recommendations-db"}},
		{"the broker", map[int]string{3: "nats"}},
	} {
		t := table{title: "L4. Without " + lost.title, note: "One container is away for a minute during the traffic of L1. Failed counts all requests of the run, and recovery is the time from its start until the last failure."}
		if len(all) > 0 {
			t.note = ""
		}
		for _, flow := range []string{"browse", "recommendations", "cart", "checkout"} {
			for _, what := range []struct{ title, measure, unit string }{
				{", failed", flow + "_failed.rate", "%"}, {", recovery", "recovery " + flow, "s"}} {
				r := row{title: flow + what.title, test: "L4", measure: what.measure, unit: what.unit}
				for stage := 1; stage <= 3; stage++ {
					if lost.targets[stage] == "" {
						r.none = append(r.none, stage)
					} else {
						r.target += "/" + strconv.Itoa(stage) + lost.targets[stage] + "/"
					}
				}
				t.rows = append(t.rows, r)
			}
		}
		all = append(all, t)
	}
	return all
}

// of tells whether a result belongs to this row.
func (r row) of(result Result) bool {
	return result.Test == r.test && (r.target == "" || strings.Contains(r.target, "/"+strconv.Itoa(result.Stage)+result.Target+"/"))
}

func (r row) value(result Result) (float64, bool) {
	if flow, ok := strings.CutPrefix(r.measure, "recovery "); ok {
		last, failed := result.Measures[flow+"_failed_at_s.max"]
		if !failed {
			return 0, true
		}
		return max(0, last-result.Measures["started_at_s"]), true
	}
	value, ok := result.Measures[r.measure]
	if r.unit == "%" {
		value *= 100
	}
	return value, ok
}

// cell is the median and the range over the repeats.
func (r row) cell(results []Result, stage int) string {
	if slices.Contains(r.none, stage) {
		return "none"
	}
	var values []float64
	for _, result := range results {
		if result.Stage == stage && r.of(result) {
			if value, ok := r.value(result); ok {
				values = append(values, value)
			}
		}
	}
	if len(values) == 0 {
		return notMeasured
	}
	slices.Sort(values)
	middle := (values[(len(values)-1)/2] + values[len(values)/2]) / 2
	text := strings.TrimSpace(short(middle) + " " + r.unit)
	if len(values) > 1 {
		text += fmt.Sprintf(" (%s to %s)", short(values[0]), short(values[len(values)-1]))
	}
	return text
}

func short(value float64) string {
	switch {
	case value == float64(int(value)):
		return strconv.Itoa(int(value))
	case value < 10:
		return strconv.FormatFloat(value, 'f', 2, 64)
	case value < 100:
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
	return strconv.FormatFloat(value, 'f', 0, 64)
}

// writeReport turns the valid results into the page. A dry run never gets into it.
func writeReport(protocol Protocol, folder, target string) error {
	paths, err := filepath.Glob(filepath.Join(folder, "*.json"))
	if err != nil {
		return err
	}
	var results []Result
	versions := map[int]Version{}
	refused := 0
	for _, path := range paths {
		result, err := load(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if result.Dry || len(result.Problems) > 0 {
			refused++
			continue
		}
		if result.Stage == 3 && result.Commit != protocol.Stage3 {
			return fmt.Errorf("%s: its results come from commit %s, and the protocol measures %s. Measure stage 3 again", path, result.Commit, protocol.Stage3)
		}
		if known, ok := versions[result.Stage]; ok && known != result.Version {
			return fmt.Errorf("the results of stage %d come from different code or rows. Measure it again", result.Stage)
		}
		versions[result.Stage] = result.Version
		results = append(results, result)
	}
	text := strings.ReplaceAll(page, "<!-- tables -->", render(results))
	text = strings.ReplaceAll(text, "<!-- runs -->", about(protocol, results, refused))
	text = strings.ReplaceAll(text, "<!-- commits -->", commits(protocol, versions))
	return os.WriteFile(target, []byte(text), 0o644)
}

// commits says which code each stage runs: that of its results, or what the next measurement will take.
func commits(protocol Protocol, versions map[int]Version) string {
	plan := map[int]string{1: "the tag `stage-1-monolith`", 2: "the tag `stage-2-modular`", 3: "`" + protocol.Stage3 + "`"}
	text := "| | Commit |\n|---|---|"
	for stage := 1; stage <= 3; stage++ {
		if version, ok := versions[stage]; ok {
			plan[stage] = "`" + version.Commit + "`"
		}
		text += fmt.Sprintf("\n| Stage %d | %s |", stage, plan[stage])
	}
	return text
}

func render(results []Result) string {
	var text strings.Builder
	for _, t := range tables {
		fmt.Fprintf(&text, "### %s\n\n", t.title)
		if t.note != "" {
			fmt.Fprintf(&text, "%s\n\n", t.note)
		}
		text.WriteString("| | Stage 1 | Stage 2 | Stage 3 |\n|---|---|---|---|\n")
		for _, r := range t.rows {
			title := strings.ToUpper(r.title[:1]) + r.title[1:]
			fmt.Fprintf(&text, "| %s | %s | %s | %s |\n", title, r.cell(results, 1), r.cell(results, 2), r.cell(results, 3))
		}
		text.WriteString("\n")
	}
	return strings.TrimSpace(text.String())
}

// about says how many runs stand behind the tables, and in which state the laptop was.
func about(protocol Protocol, results []Result, refused int) string {
	planned := len(protocol.Runs())
	if len(results) == 0 {
		return fmt.Sprintf("No run of %d has been made yet. %s means: measured at the end, on all three stages.", planned, notMeasured)
	}
	hot, busy := 0, 0
	for _, result := range results {
		if result.After.Throttled > result.Before.Throttled {
			hot++
		}
		if result.Before.OtherWork > 0 {
			busy++
		}
	}
	first := results[0]
	return fmt.Sprintf("%d of %d runs are in the tables, and %d were refused because of a problem. %s means that the run is missing. "+
		"The computer: %s. In %d runs the processor slowed down because of its heat, and in %d other containers were running.",
		len(results), planned, refused, notMeasured, first.Before.Description, hot, busy)
}

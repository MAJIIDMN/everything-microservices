package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Version tells the code and the rows of a stage. Another commit or other rows are another experiment.
type Version struct {
	Commit string `json:"commit"`
	Seed   string `json:"seed"`
}

// Result is what one run has found. A run with problems is not part of any table.
type Result struct {
	Run      string             `json:"run"`
	Test     string             `json:"test"`
	Stage    int                `json:"stage"`
	Target   string             `json:"target,omitempty"`
	Repeat   int                `json:"repeat"`
	Protocol string             `json:"protocol"`
	Settings Test               `json:"settings"`
	Dry      bool               `json:"dry,omitempty"`
	Version                     // what the stage runs
	Started  time.Time          `json:"started"`
	Seconds  float64            `json:"seconds"`
	Before   Machine            `json:"before"`
	After    Machine            `json:"after"`
	Measures map[string]float64 `json:"measures"`
	Audit    string             `json:"audit,omitempty"`
	Problems []string           `json:"problems"`
	Earlier  [][]string         `json:"earlier,omitempty"` // problems of the tries before, so that nobody picks the good ones in silence
}

// measure makes one run from start to end. It returns a result in every case.
func measure(ctx context.Context, p Protocol, r Run, version Version) Result {
	result := Result{Run: r.Name(), Test: r.ID, Stage: r.Stage, Target: r.Target, Repeat: r.Repeat, Protocol: p.Name, Settings: r.Test,
		Dry: p.Dry, Version: version, Started: time.Now().UTC(), Measures: map[string]float64{}, Problems: []string{}}
	result.Before = machine(ctx)
	shop, err := newShop(r.Stage)
	if err == nil {
		switch r.ID {
		case "L7":
			err = shop.atRest(ctx, p, &result)
		case "L8":
			err = shop.change(ctx, &result)
		default:
			err = shop.traffic(ctx, p, r, &result)
		}
		err = errors.Join(err, shop.remove(context.WithoutCancel(ctx)))
	}
	if err != nil {
		result.Problems = append(result.Problems, err.Error())
	}
	result.After = machine(ctx)
	if result.Before.OnBattery || result.After.OnBattery {
		result.problem("the laptop ran on its battery")
	}
	result.Seconds = time.Since(result.Started).Round(time.Second).Seconds()
	return result
}

// countsFor tells whether this result makes the run unnecessary.
func (r *Result) countsFor(run Run, version Version) bool {
	return len(r.Problems) == 0 && r.Version == version && reflect.DeepEqual(r.Settings, run.Test)
}

func (r *Result) problem(format string, args ...any) {
	r.Problems = append(r.Problems, fmt.Sprintf(format, args...))
}

// traffic is every test with visitors: L1 to L6.
func (s *Shop) traffic(ctx context.Context, p Protocol, r Run, result *Result) error {
	seed := fmt.Sprint(s.stage)
	if r.ID == "L5" {
		seed = "3-core"
	}
	if _, err := s.start(ctx, seed); err != nil {
		return err
	}
	before, err := s.orders(ctx)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "everything-ms-load-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	if err := s.visitors(ctx, work, r.People); err != nil {
		return err
	}

	event := func(context.Context, time.Time) error { return nil }
	switch r.ID {
	case "L4":
		event = func(ctx context.Context, began time.Time) error { return s.outage(ctx, r, began, result) }
	case "L5":
		event = func(ctx context.Context, _ time.Time) error { return s.cutOver(ctx, r, result) }
	case "L6":
		event = func(ctx context.Context, _ time.Time) error { return s.restartBroker(ctx, r, result) }
	}
	if err := s.k6(ctx, p, r, work, event); err != nil {
		return err
	}
	if err := readSummary(filepath.Join(work, "summary.json"), result.Measures); err != nil {
		return err
	}
	after, err := s.settle(ctx, result)
	if err != nil {
		return err
	}
	result.judge(before, after)
	if r.ID == "L2" {
		result.Measures["held_rate"] = held(result.Measures, r.Test)
	}
	if result.Audit, err = s.audit(ctx); err != nil {
		result.problem("the audit fails: %v", err)
	}
	return nil
}

// visitors writes down who comes and what there is to buy.
func (s *Shop) visitors(ctx context.Context, work string, people int) error {
	tokens, err := signIn(ctx, people)
	if err != nil {
		return err
	}
	db, err := s.connect(ctx, s.mainDatabase())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close(ctx) }()
	table := "courses"
	if s.stage > 1 {
		table = "catalog.courses"
	}
	rows, err := db.Query(ctx, "SELECT id::text AS id, slug FROM "+table+" ORDER BY slug")
	if err != nil {
		return err
	}
	type course struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}
	courses, err := pgx.CollectRows(rows, pgx.RowToStructByName[course])
	if err != nil {
		return err
	}
	for name, content := range map[string]any{"tokens.json": tokens, "courses.json": courses} {
		text, err := json.Marshal(content)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(work, name), text, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// k6 sends the visitors. event happens to the shop meanwhile, some time after the measurement began.
func (s *Shop) k6(ctx context.Context, p Protocol, r Run, work string, event func(context.Context, time.Time) error) error {
	script, address := "mixed.js", "http://market:8080"
	switch r.ID {
	case "L2":
		script = "saturation.js"
	case "L3":
		script = "checkout.js"
	}
	if s.stage == 3 {
		address = "http://gateway:8080"
	}
	here, err := os.Getwd()
	if err != nil {
		return err
	}
	const name = "everything-ms-load-k6"
	defer func() { _, _ = docker(context.WithoutCancel(ctx), "rm", "--force", name) }()
	planned := time.Duration(p.WarmUp) + time.Duration(r.Measure)
	ctx, cancel := context.WithTimeout(ctx, planned+90*time.Second)
	defer cancel()
	run := exec.CommandContext(ctx, "docker", "run", "--rm", "--name", name, "--network", s.project()+"_front",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--memory", "1g", "--cpus", "2",
		"--volume", filepath.Join(here, "load")+":/load:ro", "--volume", work+":/run",
		"--env", "BASE_URL="+address, "--env", fmt.Sprintf("RATE=%d", r.Rate), "--env", fmt.Sprintf("STEPS=%d", r.Steps),
		"--env", fmt.Sprintf("WARMUP=%g", time.Duration(p.WarmUp).Seconds()), "--env", fmt.Sprintf("MEASURE=%g", time.Duration(r.Measure).Seconds()),
		k6, "run", "--quiet", "--no-usage-report", "/load/"+script)
	output, err := run.StderrPipe()
	if err != nil {
		return err
	}
	run.Stdout = run.Stderr
	if err := run.Start(); err != nil {
		return err
	}
	happened := make(chan error, 1)
	said, first := []string{}, true
	for lines := bufio.NewScanner(output); lines.Scan(); {
		if first && strings.Contains(lines.Text(), "started") {
			first = false
			began := time.Now().Add(time.Duration(p.WarmUp))
			go func() {
				wait(ctx, time.Until(began))
				happened <- event(ctx, began)
			}()
			continue
		}
		if len(said) < 20 {
			said = append(said, lines.Text())
		}
	}
	err = run.Wait()
	if first {
		return fmt.Errorf("k6 did not start: %w\n%s", err, strings.Join(said, "\n"))
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 99 && r.ID == "L2" {
		err = nil // it ended early, far beyond the limit
	}
	if err != nil {
		cancel()
		return errors.Join(fmt.Errorf("k6: %w\n%s", err, strings.Join(said, "\n")), <-happened)
	}
	for _, line := range said {
		fmt.Println("   ", line[:min(len(line), 250)])
	}
	return <-happened
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// outage stops one container for a while. When it is back, the last request that failed tells how long
// the shop took to recover.
func (s *Shop) outage(ctx context.Context, r Run, began time.Time, result *Result) error {
	wait(ctx, time.Duration(r.After))
	if _, err := s.compose(ctx, "stop", "--timeout", "10", r.Target); err != nil {
		return err
	}
	result.Measures["stopped_at_s"] = time.Since(began).Seconds()
	wait(ctx, time.Duration(r.Outage))
	result.Measures["started_at_s"] = time.Since(began).Seconds()
	_, err := s.compose(ctx, "start", r.Target)
	return err
}

func (s *Shop) cutOver(ctx context.Context, r Run, result *Result) error {
	for _, args := range [][]string{{"payments"}, {"recommendations", "100"}} {
		wait(ctx, time.Duration(r.After))
		began := time.Now()
		if _, err := s.compose(ctx, append([]string{"run", "--rm", "operator", "cutover"}, args...)...); err != nil {
			return err
		}
		result.Measures["cutover_"+args[0]+"_s"] = time.Since(began).Seconds()
	}
	return nil
}

// restartBroker looks twice a second how long the oldest event waits, from the restart to the end.
func (s *Shop) restartBroker(ctx context.Context, r Run, result *Result) error {
	wait(ctx, time.Duration(r.After))
	restarted := make(chan error, 1)
	go func() {
		_, err := s.compose(ctx, "restart", "--timeout", "10", "nats")
		restarted <- err
	}()
	waiting := map[string]string{
		"core-db":     `SELECT min(occurred_at) FROM (SELECT occurred_at FROM catalog.outbox WHERE published_at IS NULL UNION ALL SELECT occurred_at FROM ordering.outbox WHERE published_at IS NULL UNION ALL SELECT occurred_at FROM learning.outbox WHERE published_at IS NULL) AS events`,
		"payments-db": `SELECT min(occurred_at) FROM payments.outbox WHERE published_at IS NULL`,
	}
	databases := map[string]*pgx.Conn{}
	for name := range waiting {
		db, err := s.connect(ctx, name)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close(context.WithoutCancel(ctx)) }()
		databases[name] = db
	}
	longest := time.Duration(0)
	for end := time.Now().Add(time.Duration(r.Measure) - time.Duration(r.After)); time.Now().Before(end); wait(ctx, 500*time.Millisecond) {
		for name, sql := range waiting {
			var oldest *time.Time
			if err := databases[name].QueryRow(ctx, sql).Scan(&oldest); err != nil {
				return errors.Join(err, <-restarted)
			}
			if oldest != nil {
				longest = max(longest, time.Since(*oldest))
			}
		}
	}
	result.Measures["outbox_age_s"] = longest.Seconds()
	return <-restarted
}

// counts is what the database knows about the orders.
type counts struct{ completed, moving, givenUp int } // givenUp: nobody has ever heard of the accepted payment

func (s *Shop) orders(ctx context.Context) (c counts, err error) {
	db, err := s.connect(ctx, s.mainDatabase())
	if err != nil {
		return c, err
	}
	defer func() { _ = db.Close(ctx) }()
	sql := `SELECT count(*) FILTER (WHERE status = 'completed'),
		count(*) FILTER (WHERE status IN ('paid', 'refund_pending') OR payment_status = 'processing'),
		count(*) FILTER (WHERE payment_failure_code IN ('not_started', 'not_received')) FROM ordering.orders`
	if s.stage == 1 {
		sql = `SELECT count(*) FILTER (WHERE status = 'completed'), count(*) FILTER (WHERE status IN ('paid', 'refund_pending')
			OR id IN (SELECT order_id FROM payments WHERE status = 'processing')),
			count(*) FILTER (WHERE id IN (SELECT order_id FROM payments WHERE failure_code IN ('not_started', 'not_received'))) FROM orders`
	}
	return c, db.QueryRow(ctx, sql).Scan(&c.completed, &c.moving, &c.givenUp)
}

// settle waits until no order is on its way any more. What still moves after five minutes is stuck.
func (s *Shop) settle(ctx context.Context, result *Result) (c counts, err error) {
	began := time.Now()
	for {
		if c, err = s.orders(ctx); err != nil || c.moving == 0 || time.Since(began) > 5*time.Minute || ctx.Err() != nil {
			break
		}
		wait(ctx, 2*time.Second)
	}
	result.Measures["stuck_orders"] = float64(c.moving)
	result.Measures["settled_after_s"] = time.Since(began).Seconds()
	return c, errors.Join(err, ctx.Err())
}

// judge compares what the visitors were told with what the database holds. Status codes alone would
// also be fine in a shop that sells nothing.
func (r *Result) judge(before, after counts) {
	accepted, sold := int(r.Measures["payments_accepted.count"]), after.completed-before.completed
	r.Measures["sold"] = float64(sold)
	if sold == 0 {
		r.problem("nobody has bought anything")
	}
	found := sold + after.moving
	if r.Settings.Outage > 0 {
		// During an outage payments may never hear of an accepted payment. No money moves, and a minute later
		// the learner can pay again, see docs/adr/0007. In every other run that is a mistake.
		givenUp := after.givenUp - before.givenUp
		r.Measures["payments_given_up"] = float64(givenUp)
		found += givenUp
	}
	if found < accepted {
		r.problem("%d payments were accepted, and only %d orders are completed", accepted, sold)
	}
	// A visitor whose answer got lost does not count as accepted, and may still get the course.
	lost := 0.0
	for name, value := range r.Measures {
		if strings.HasSuffix(name, "_failed.passes") { // k6 counts here how often "failed" was true
			lost += value
		}
	}
	if sold > accepted && lost == 0 {
		r.problem("%d orders are completed, and only %d payments were accepted", sold, accepted)
	}
	if (r.Test == "L1" || r.Test == "L3") && r.Measures["dropped_iterations.count"] > 0 {
		r.problem("%g visitors were not sent, so the rate was not the same as in the other stages", r.Measures["dropped_iterations.count"])
	}
}

// held returns the highest rate up to which every step of L2 was good.
func held(measures map[string]float64, test Test) float64 {
	best, rate := 0.0, float64(test.Rate)
	seconds := time.Duration(test.Measure).Seconds() / float64(test.Steps) * 0.8 // the first fifth of a step does not count
	for range test.Steps {
		name := "step_" + strconv.Itoa(int(rate+0.5))
		served := measures[name+"_visits.count"] >= 0.95*float64(int(rate+0.5))*seconds
		if !served || measures[name+"_ms.p(95)"] > 500 || measures[name+"_failed.rate"] > 0.01 {
			break
		}
		best = float64(int(rate + 0.5))
		rate *= 1.25
	}
	return best
}

// readSummary takes the numbers of k6 as "metric.statistic".
func readSummary(path string, into map[string]float64) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var summary struct {
		Metrics map[string]struct{ Values map[string]float64 }
	}
	if err := json.Unmarshal(content, &summary); err != nil {
		return err
	}
	for name, metric := range summary.Metrics {
		if strings.Contains(name, "{") || strings.HasPrefix(name, "data_") || strings.HasPrefix(name, "http_") {
			continue
		}
		for statistic, value := range metric.Values {
			into[name+"."+statistic] = value
		}
	}
	return nil
}

// atRest is L7: how long the start takes, and what the stage needs while nobody visits it.
func (s *Shop) atRest(ctx context.Context, p Protocol, result *Result) error {
	took, err := s.start(ctx, fmt.Sprint(s.stage))
	if err != nil {
		return err
	}
	result.Measures["start_s"] = took.Seconds()
	wait(ctx, time.Duration(p.Rest))
	images := map[string]bool{}
	serving := containers(s.stage)
	if s.stage == 3 {
		serving = append(serving, "cores")
	}
	for _, service := range serving {
		id, err := s.compose(ctx, "ps", "--quiet", service)
		if err != nil {
			return err
		}
		id = strings.TrimSpace(id)
		used, err := docker(ctx, "stats", "--no-stream", "--format", "{{.MemUsage}}", id)
		if err != nil {
			return err
		}
		mb, err := megabytes(used)
		if err != nil {
			return err
		}
		result.Measures["memory_mb"] += mb
		image, err := docker(ctx, "inspect", "--format", "{{.Image}}", id)
		if err != nil {
			return err
		}
		images[strings.TrimSpace(image)] = true
	}
	for image := range images {
		size, err := docker(ctx, "image", "inspect", "--format", "{{.Size}}", image)
		if err != nil {
			return err
		}
		result.Measures["images_mb"] += number(strings.TrimSpace(size)) / 1e6
	}
	result.Measures["containers"] = float64(len(serving))
	return ctx.Err()
}

// megabytes reads "12.5MiB / 1GiB".
func megabytes(text string) (float64, error) {
	used, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	for unit, factor := range map[string]float64{"KiB": 1.0 / 1024, "MiB": 1, "GiB": 1024} {
		if value, ok := strings.CutSuffix(used, unit); ok {
			parsed, err := strconv.ParseFloat(value, 64)
			return parsed * factor, err
		}
	}
	return 0, fmt.Errorf("docker stats says %q", text)
}

// change is L8: one rule of payments becomes stricter, and the shop gets the new version. The report
// of the provider may be 4 minutes old and not 5.
func (s *Shop) change(ctx context.Context, result *Result) (err error) {
	service, image := "market", fmt.Sprintf("everything-ms-market:stage-%d", s.stage)
	if s.stage == 3 {
		service, image = "payments", "everything-ms-payments:load"
	}
	if _, err := s.start(ctx, fmt.Sprint(s.stage)); err != nil {
		return err
	}
	source := filepath.Join(folder, fmt.Sprint(s.stage))
	changed, err := os.MkdirTemp("", "everything-ms-load-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(changed) }()
	for _, part := range []string{"cmd", "internal", "contracts", "deploy"} {
		if err := os.CopyFS(filepath.Join(changed, part), os.DirFS(filepath.Join(source, part))); err != nil {
			return err
		}
	}
	for _, part := range []string{"go.mod", "go.sum", ".dockerignore"} {
		content, err := os.ReadFile(filepath.Join(source, part))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(changed, part), content, 0o644); err != nil {
			return err
		}
	}
	files, err := makeStricter(changed)
	if err != nil {
		return err
	}
	result.Measures["files"] = float64(files)

	if _, err := docker(ctx, "tag", image, image+"-before"); err != nil {
		return err
	}
	defer func() { // the other runs need the image without the change
		clean := context.WithoutCancel(ctx)
		_, back := docker(clean, "tag", image+"-before", image)
		_, gone := docker(clean, "rmi", image+"-before")
		err = errors.Join(err, back, gone)
	}()
	began := time.Now()
	if _, err := docker(ctx, "build", "--quiet", "--target", service, "--tag", image, "--file", filepath.Join(changed, "deploy/Dockerfile"), changed); err != nil {
		return err
	}
	result.Measures["build_s"] = time.Since(began).Seconds()
	began = time.Now()
	if _, err := s.compose(ctx, "up", "--detach", "--no-build", "--no-deps", "--wait", service); err != nil {
		return err
	}
	result.Measures["deploy_s"] = time.Since(began).Seconds()
	result.Measures["restarted"] = 1
	return nil
}

func makeStricter(folder string) (files int, err error) {
	err = filepath.WalkDir(filepath.Join(folder, "internal"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		stricter := strings.Replace(string(content), "const signatureLife = 300", "const signatureLife = 240", 1)
		if stricter == string(content) {
			return nil
		}
		files++
		return os.WriteFile(path, []byte(stricter), 0o644)
	})
	if err == nil && files == 0 {
		err = errors.New("the rule to change was not found")
	}
	return files, err
}

func save(path string, result Result) error {
	content, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(content, '\n'), 0o644)
}

func load(path string) (Result, error) {
	var result Result
	file, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(file)
	if err != nil {
		return result, err
	}
	return result, json.Unmarshal(content, &result)
}

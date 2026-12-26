package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	folder = ".stages" // everything that the measurements make, except for their results
	port   = "18096"
	k6     = "grafana/k6:2.4.0@sha256:d41bb79cd8de5a7ad619b53570e3712633e8bff0937010a5c6c57a4747e7a276"
	helper = "postgres:17.12-alpine3.25@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325"
)

// Shop is one running stage that belongs to the measurements. Its containers have names of their own,
// so it does not touch the one of `make up`.
type Shop struct {
	stage int
	env   []string
}

func newShop(stage int) (*Shop, error) {
	here, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	project := fmt.Sprintf("everything-ms-load-%d", stage)
	return &Shop{stage: stage, env: append(os.Environ(),
		"COMPOSE_ENV_FILES="+filepath.Join(here, folder, "env"),
		"STAGE_SOURCE="+filepath.Join(here, folder, fmt.Sprint(stage)),
		fmt.Sprintf("STAGE%d_NAME=%s", stage, project), "STAGE_TAG=load",
		"STAGE_PORT="+port, "STAGE3_PORT="+port, "STAGE_PROVIDER_PORT=18097", "STAGE3_PROVIDER_PORT=18097",
		"STAGE3_SUBNET=10.231.21", "STAGE3_ROUTES="+filepath.Join(here, folder, "routes"),
		fmt.Sprintf("STAGE3_USER=%d:%d", os.Getuid(), os.Getgid()),
	)}, nil
}

func (s *Shop) project() string { return fmt.Sprintf("everything-ms-load-%d", s.stage) }

func (s *Shop) volumes() []string {
	if s.stage < 3 {
		return []string{"db"}
	}
	return []string{"core-db", "payments-db", "recommendations-db", "nats"}
}

// command runs a program and returns what it prints. An error holds what it complained about.
func command(ctx context.Context, env []string, name string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, name, args...)
	c.Env = env
	c.Cancel = func() error { return c.Process.Signal(os.Interrupt) }
	c.WaitDelay = 30 * time.Second
	var output, problems bytes.Buffer
	c.Stdout, c.Stderr = &output, &problems
	if err := c.Run(); err != nil {
		text := strings.TrimSpace(output.String() + problems.String())
		return output.String(), fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args[:min(len(args), 8)], " "), err, text[max(0, len(text)-1500):])
	}
	return output.String(), nil
}

func docker(ctx context.Context, args ...string) (string, error) {
	return command(ctx, nil, "docker", args...)
}

func (s *Shop) compose(ctx context.Context, args ...string) (string, error) {
	return command(ctx, s.env, "docker", append([]string{"compose", "--file", deployed(s.stage, fmt.Sprintf("compose.stage%d.yaml", s.stage))}, args...)...)
}

// deployed is the path of a file that says how a stage runs. Stage 3 brings its own ones in its commit, so
// a change on main changes nothing that is measured. The first two stages had none.
func deployed(stage int, file string) string {
	if stage < 3 {
		return filepath.Join("deploy", file)
	}
	return filepath.Join(folder, fmt.Sprint(stage), "deploy", file)
}

// remove takes the stage away with its data. The seed stays.
func (s *Shop) remove(ctx context.Context) error {
	_, err := s.compose(ctx, "--profile", "*", "down", "--volumes", "--remove-orphans", "--timeout", "10")
	return err
}

// start brings back the data of a seed and starts the stage. It returns the time from the start until
// the shop says that it is ready.
func (s *Shop) start(ctx context.Context, seed string) (time.Duration, error) {
	if err := s.remove(ctx); err != nil { // of a run that was stopped
		return 0, err
	}
	if _, err := s.compose(ctx, "up", "--no-start", "--no-build"); err != nil {
		return 0, err
	}
	if err := s.copyVolumes(ctx, seedVolumes(seed), s.project()+"_"); err != nil {
		return 0, err
	}
	if err := s.restoreRoutes(seed); err != nil {
		return 0, err
	}
	return s.up(ctx)
}

func (s *Shop) up(ctx context.Context) (time.Duration, error) {
	started := time.Now()
	if _, err := s.compose(ctx, "up", "--detach", "--no-build", "--wait"); err != nil {
		return 0, err
	}
	for ; ; time.Sleep(50 * time.Millisecond) {
		answer, err := http.Get("http://127.0.0.1:" + port + "/readyz")
		if err == nil {
			_ = answer.Body.Close()
			if answer.StatusCode == http.StatusOK {
				return time.Since(started), nil
			}
		}
		if time.Since(started) > time.Minute || ctx.Err() != nil {
			return 0, errors.Join(errors.New("the stage does not get ready"), err, ctx.Err())
		}
	}
}

// save keeps the data of a stage that has stopped as a seed.
func (s *Shop) save(ctx context.Context, seed string) error {
	if _, err := s.compose(ctx, "stop", "--timeout", "60"); err != nil {
		return err
	}
	for _, volume := range s.volumes() {
		name := seedVolumes(seed) + volume
		_, _ = docker(ctx, "volume", "rm", name) // there is none at the first time
		if _, err := docker(ctx, "volume", "create", name); err != nil {
			return err
		}
	}
	if err := s.copyVolumes(ctx, s.project()+"_", seedVolumes(seed)); err != nil {
		return err
	}
	if s.stage == 3 {
		return os.CopyFS(routesOf(seed), os.DirFS(filepath.Join(folder, "routes")))
	}
	return nil
}

func seedVolumes(seed string) string { return "everything-ms-seed-" + seed + "-" }
func routesOf(seed string) string    { return filepath.Join(folder, "routes-"+seed) }

func (s *Shop) copyVolumes(ctx context.Context, from, to string) error {
	args := []string{"run", "--rm", "--network", "none"}
	for _, volume := range s.volumes() {
		args = append(args, "--volume", from+volume+":/from/"+volume+":ro", "--volume", to+volume+":/to/"+volume)
	}
	_, err := docker(ctx, append(args, "--entrypoint", "cp", helper, "-a", "/from/.", "/to/")...)
	return err
}

func (s *Shop) restoreRoutes(seed string) error {
	if s.stage < 3 {
		return nil
	}
	// The program that lists the cores writes a new one. An old one would call the stage ready too early.
	if err := os.RemoveAll(filepath.Join(folder, "routes", "cores.yaml")); err != nil {
		return err
	}
	source := routesOf(seed)
	for _, name := range []string{"payments.yaml", "recommendations.yaml", "core.yaml"} {
		content, err := os.ReadFile(filepath.Join(source, name))
		target := filepath.Join(folder, "routes", name)
		if errors.Is(err, os.ErrNotExist) { // this module still works in the core
			if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, content, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// connect opens a database of the shop. Its network is closed, but this computer can reach a
// container by its address.
func (s *Shop) connect(ctx context.Context, service string) (*pgx.Conn, error) {
	id, err := s.compose(ctx, "ps", "--quiet", service)
	if err != nil {
		return nil, err
	}
	address, err := docker(ctx, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	user, password := "market", secret("CORE_DB_PASSWORD")
	switch service {
	case "payments-db":
		user, password = "payments", secret("PAYMENTS_DB_PASSWORD")
	case "recommendations-db":
		user, password = "recommendations", secret("RECOMMENDATIONS_DB_PASSWORD")
	}
	return pgx.Connect(ctx, fmt.Sprintf("postgres://%s:%s@%s:5432/%[1]s", user, password, strings.TrimSpace(address)))
}

func (s *Shop) mainDatabase() string {
	if s.stage < 3 {
		return "db"
	}
	return "core-db"
}

// secret reads a setting of the stages that the measurements start.
func secret(name string) string {
	content, _ := os.ReadFile(filepath.Join(folder, "env"))
	for line := range strings.Lines(string(content)) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), name+"="); ok {
			return value
		}
	}
	return ""
}

// audit compares orders, payments and enrolments. Stage 1 has no such command, because one transaction
// writes all three there. So the audit of stage 2 looks at its data, after the migration to stage 2.
func (s *Shop) audit(ctx context.Context) (string, error) {
	if s.stage == 1 {
		if _, err := s.compose(ctx, "stop", "market"); err != nil {
			return "", err
		}
		run := func(what string) (string, error) {
			return docker(ctx, "run", "--rm", "--network", s.project()+"_data",
				"--env", "MARKET_DATABASE_URL=postgres://market:"+secret("CORE_DB_PASSWORD")+"@db:5432/market",
				"--env", "MARKET_TOKEN_SECRET="+secret("MARKET_TOKEN_SECRET"), "--env", "MARKET_WEBHOOK_SECRET="+secret("WEBHOOK_SECRET"),
				"--env", "MARKET_PROVIDER_URL=http://nobody", "everything-ms-market:stage-2", what)
		}
		if _, err := run("migrate"); err != nil {
			return "", err
		}
		return s.withIndex(ctx, func() (string, error) { return run("audit") })
	}
	if s.stage == 2 {
		return s.withIndex(ctx, func() (string, error) { return s.compose(ctx, "run", "--rm", "migrate", "audit") })
	}
	return s.compose(ctx, "run", "--rm", "operator", "audit")
}

// withIndex helps the audit of stage 2, which counts the owners of each course and takes minutes with
// this many. The index is gone before a visitor comes.
func (s *Shop) withIndex(ctx context.Context, audit func() (string, error)) (string, error) {
	db, err := s.connect(ctx, "db")
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(context.WithoutCancel(ctx)) }()
	if _, err := db.Exec(ctx, "CREATE INDEX for_the_audit ON learning.enrolments (course_id)"); err != nil {
		return "", err
	}
	report, err := audit()
	_, gone := db.Exec(ctx, "DROP INDEX learning.for_the_audit")
	return report, errors.Join(err, gone)
}

// signIn returns an access token for each of the first learners of the seed.
//
// It is the login of the shop itself, before the warm-up, because the tokens of the stages differ. So
// Argon2, which is slow by design, and the limits for logins and registrations are not in the numbers.
func signIn(ctx context.Context, people int) ([]string, error) {
	tokens, errs := make([]string, people), make([]error, people)
	var wait sync.WaitGroup
	turns := make(chan struct{}, 4)
	for i := range people {
		wait.Go(func() {
			turns <- struct{}{}
			defer func() { <-turns }()
			if ctx.Err() != nil {
				return
			}
			body := fmt.Sprintf(`{"email": "user%d@load.example.com", "password": "load-test-only"}`, 51+i)
			answer, err := http.Post("http://127.0.0.1:"+port+"/v1/auth/login", "application/json", strings.NewReader(body))
			if err != nil {
				errs[i] = err
				return
			}
			defer func() { _ = answer.Body.Close() }()
			var session struct {
				AccessToken string `json:"access_token"`
			}
			errs[i] = json.NewDecoder(answer.Body).Decode(&session)
			if session.AccessToken == "" {
				errs[i] = fmt.Errorf("the login of learner %d answers %d", 51+i, answer.StatusCode)
			}
			tokens[i] = session.AccessToken
		})
	}
	wait.Wait()
	return tokens, errors.Join(append(errs, ctx.Err())...)
}

// prepare builds the stages and makes the seeds, unless they are there already. It returns what
// each stage runs, so that a result can name it.
func prepare(ctx context.Context, p Protocol) (map[int]Version, error) {
	if err := os.MkdirAll(filepath.Join(folder, "routes"), 0o755); err != nil {
		return nil, err
	}
	env := filepath.Join(folder, "env")
	if _, err := os.Stat(env); errors.Is(err, os.ErrNotExist) {
		secrets, err := command(ctx, os.Environ(), "scripts/stage3-env.sh")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(env, []byte(secrets), 0o600); err != nil {
			return nil, err
		}
	}
	commits := map[int]string{}
	for stage := 1; stage <= 3; stage++ {
		fmt.Printf("stage %d: code and images\n", stage)
		if _, err := command(ctx, os.Environ(), "scripts/source.sh", fmt.Sprint(stage), p.Stage3); err != nil {
			return nil, err
		}
		commit, err := os.ReadFile(filepath.Join(folder, fmt.Sprint(stage), "commit"))
		if err != nil {
			return nil, err
		}
		commits[stage] = strings.TrimSpace(string(commit))
		shop, err := newShop(stage)
		if err != nil {
			return nil, err
		}
		if _, err := shop.compose(ctx, "build", "--quiet"); err != nil {
			return nil, err
		}
	}
	sql, err := os.ReadFile("load/seed.sql")
	if err != nil {
		return nil, err
	}
	first := fmt.Sprintf("%s %x", commits[1], sha256.Sum256(append(sql, secret("CORE_DB_PASSWORD")...)))
	const third = " 2" // count up when seedStage3 changes
	made, err := makeSeeds(ctx, filepath.Join(folder, "seeds.json"), []seed{
		{"1", first, []string{"1"}, func(ctx context.Context) error { return seedStage1(ctx, string(sql)) }},
		{"2", first + commits[2], []string{"2"}, seedStage2},
		{"3", first + commits[3] + third, []string{"3-core", "3"}, seedStage3},
	})
	if err != nil {
		return nil, err
	}
	versions := map[int]Version{}
	for stage, commit := range commits {
		versions[stage] = Version{Commit: commit, Seed: fmt.Sprintf("%.12x", sha256.Sum256([]byte(made[fmt.Sprint(stage)])))}
	}
	return versions, nil
}

// seed is the data of one stage. The key says what it was made from, and copies are the names of its volumes.
type seed struct {
	stage, key string
	copies     []string
	make       func(context.Context) error
}

// makeSeeds makes those that are missing. The file at path remembers the keys of the others, but only
// Docker knows whether their volumes are still there.
func makeSeeds(ctx context.Context, path string, seeds []seed) (map[string]string, error) {
	made := map[string]string{}
	if content, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(content, &made); err != nil {
			return nil, err
		}
	}
	remember := func() error {
		content, err := json.Marshal(made)
		if err != nil {
			return err
		}
		return os.WriteFile(path, content, 0o644)
	}
	for _, seed := range seeds {
		if made[seed.stage] == seed.key {
			empty, err := emptyVolumes(ctx, seed)
			if err != nil {
				return nil, err
			}
			if empty == "" {
				continue
			}
			fmt.Printf("stage %s: its data is gone from %s\n", seed.stage, empty)
		}
		delete(made, seed.stage) // first, because a seed that is stopped halfway is none
		if err := remember(); err != nil {
			return nil, err
		}
		fmt.Printf("stage %s: 5,000 courses, 50,000 users and 200,000 orders\n", seed.stage)
		if err := seed.make(ctx); err != nil {
			return nil, fmt.Errorf("the seed of stage %s: %w", seed.stage, err)
		}
		made[seed.stage] = seed.key
		if err := remember(); err != nil {
			return nil, err
		}
	}
	return made, nil
}

// emptyVolumes names the volumes of a seed without data. It has to look inside: when a volume is gone,
// Docker makes an empty one for whoever asks for it next, and that may have happened already.
func emptyVolumes(ctx context.Context, seed seed) (string, error) {
	stage, err := strconv.Atoi(seed.stage)
	if err != nil {
		return "", err
	}
	shop, err := newShop(stage)
	if err != nil {
		return "", err
	}
	args := []string{"run", "--rm", "--network", "none"}
	for _, name := range seed.copies {
		for _, volume := range shop.volumes() {
			full := seedVolumes(name) + volume
			args = append(args, "--volume", full+":/seed/"+full+":ro")
		}
	}
	empty, err := docker(ctx, append(args, "--entrypoint", "sh", helper, "-c",
		`cd /seed && for volume in *; do [ -n "$(ls -A "$volume")" ] || echo "$volume"; done`)...)
	return strings.Join(strings.Fields(empty), ", "), err
}

func seedStage1(ctx context.Context, sql string) error {
	shop, err := newShop(1)
	if err != nil {
		return err
	}
	defer func() { _ = shop.remove(context.WithoutCancel(ctx)) }()
	if err := shop.remove(ctx); err != nil {
		return err
	}
	if _, err := shop.compose(ctx, "run", "--rm", "migrate"); err != nil {
		return err
	}
	db, err := shop.connect(ctx, "db")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close(context.WithoutCancel(ctx)) }()
	rows, vacuum, _ := strings.Cut(sql, "VACUUM") // which has to run alone
	for _, part := range []string{rows, "VACUUM" + vacuum} {
		if _, err := db.PgConn().Exec(ctx, part).ReadAll(); err != nil {
			return err
		}
	}
	return shop.save(ctx, "1")
}

// seedStage2 lets the migration of stage 2 turn the rows of stage 1 into its own.
func seedStage2(ctx context.Context) error {
	shop, err := newShop(2)
	if err != nil {
		return err
	}
	defer func() { _ = shop.remove(context.WithoutCancel(ctx)) }()
	if _, err := shop.start(ctx, "1"); err != nil {
		return err
	}
	if err := shop.tidy(ctx, "db"); err != nil {
		return err
	}
	return shop.save(ctx, "2")
}

// seedStage3 does the same, keeps the shop from before the cut-overs for L5, and then moves both
// modules into their services.
func seedStage3(ctx context.Context) error {
	shop, err := newShop(3)
	if err != nil {
		return err
	}
	defer func() { _ = shop.remove(context.WithoutCancel(ctx)) }()
	if err := shop.remove(ctx); err != nil {
		return err
	}
	if err := errors.Join(os.RemoveAll(routesOf("3")), os.RemoveAll(routesOf("3-core"))); err != nil {
		return err
	}
	for _, name := range []string{"payments.yaml", "recommendations.yaml"} {
		if err := os.Remove(filepath.Join(folder, "routes", name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	route, err := os.ReadFile(deployed(3, "traefik/routes/core.yaml"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(folder, "routes", "core.yaml"), route, 0o644); err != nil {
		return err
	}
	if _, err := shop.compose(ctx, "up", "--no-start", "--no-build"); err != nil {
		return err
	}
	if _, err := docker(ctx, "run", "--rm", "--network", "none", "--volume", seedVolumes("1")+"db:/from:ro",
		"--volume", shop.project()+"_core-db:/to", "--entrypoint", "cp", helper, "-a", "/from/.", "/to/"); err != nil {
		return err
	}
	if _, err := shop.up(ctx); err != nil {
		return err
	}
	if err := shop.tidy(ctx, "core-db"); err != nil {
		return err
	}
	if err := shop.save(ctx, "3-core"); err != nil {
		return err
	}
	if _, err := shop.up(ctx); err != nil {
		return err
	}
	for _, args := range [][]string{{"payments"}, {"recommendations", "100"}} {
		if _, err := shop.compose(ctx, append([]string{"run", "--rm", "operator", "cutover"}, args...)...); err != nil {
			return err
		}
	}
	if err := shop.tidy(ctx, "payments-db", "recommendations-db"); err != nil {
		return err
	}
	return shop.save(ctx, "3")
}

// tidy audits the new rows, and does what PostgreSQL would do by itself within the next minutes.
func (s *Shop) tidy(ctx context.Context, databases ...string) error {
	if report, err := s.audit(ctx); err != nil {
		return fmt.Errorf("%w\n%s", err, report)
	}
	for _, name := range databases {
		db, err := s.connect(ctx, name)
		if err != nil {
			return err
		}
		_, err = db.Exec(ctx, "VACUUM ANALYZE")
		if err := errors.Join(err, db.Close(ctx)); err != nil {
			return err
		}
	}
	return nil
}

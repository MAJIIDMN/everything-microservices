// Package deploy checks the Compose files of the three stages.
package deploy

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type container struct {
	Image   string
	Command []string
	Restart string
	CPUs    float64
	Memory  string `json:"mem_limit"`
	Ports   []struct {
		HostIP string `json:"host_ip"`
	}
	Environment map[string]string
	Networks    map[string]any
	DNSOptions  []string `json:"dns_opt"`
	DNSSearch   []string `json:"dns_search"`
}

func config(t *testing.T, file string) map[string]container {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("needs docker compose")
	}
	command := exec.Command("docker", "compose", "--file", file, "config", "--format", "json")
	command.Env = append(os.Environ(), "STAGE_SOURCE=.")
	for _, name := range []string{"MARKET_TOKEN_SECRET", "TOKEN_KEY", "WEBHOOK_SECRET", "PAYMENTS_SERVICE_SECRET", "CORE_DB_PASSWORD",
		"PAYMENTS_DB_PASSWORD", "RECOMMENDATIONS_DB_PASSWORD", "NATS_CORE_PASSWORD", "NATS_PAYMENTS_PASSWORD", "NATS_RECOMMENDATIONS_PASSWORD"} {
		command.Env = append(command.Env, name+"=not-a-secret")
	}
	var problems strings.Builder
	command.Stderr = &problems
	output, err := command.Output()
	if err != nil {
		t.Fatalf("%s: %v\n%s", file, err, problems.String())
	}
	var found struct{ Services map[string]container }
	if err := json.Unmarshal(output, &found); err != nil {
		t.Fatal(err)
	}
	return found.Services
}

// The stages are compared, so each gets 4 CPUs and 4 GB for everything that serves the shop: gateway,
// programs, broker and databases. The payment provider is not a part of the shop, and commands that end
// before the shop opens do not serve it.
func TestEveryStageHasTheSameBudget(t *testing.T) {
	database, provider := "", container{}
	for _, file := range []string{"compose.stage1.yaml", "compose.stage2.yaml", "compose.stage3.yaml"} {
		cpus, memory := 0.0, int64(0)
		for name, c := range config(t, file) {
			bytes, err := strconv.ParseInt(c.Memory, 10, 64)
			if err != nil || c.CPUs == 0 {
				t.Errorf("%s: %s has no limits", file, name)
			}
			for _, port := range c.Ports {
				if port.HostIP != "127.0.0.1" {
					t.Errorf("%s: %s is published on %q", file, name, port.HostIP)
				}
			}
			if name == "fakepay" {
				if provider.Image == "" {
					provider = c
				}
				if c.Image != provider.Image || c.CPUs != provider.CPUs || c.Memory != provider.Memory {
					t.Errorf("%s: another payment provider", file)
				}
				continue
			}
			if c.Restart != "unless-stopped" {
				continue
			}
			cpus, memory = cpus+c.CPUs, memory+bytes
			if strings.HasPrefix(c.Image, "postgres:") {
				settings := c.Image + strings.Join(c.Command, " ")
				if database == "" {
					database = settings
				}
				if settings != database || strings.Contains(settings, "fsync") {
					t.Errorf("%s: %s has other settings than the databases before it", file, name)
				}
			}
		}
		if math.Abs(cpus-4) > 1e-9 || memory != 4<<30 {
			t.Errorf("%s: %.2f CPUs and %d MB, want 4 and 4096", file, cpus, memory>>20)
		}
	}
}

// Docker asks the DNS of the computer for the name of a container that does not run. Some networks answer every
// name with an address of their own, which would then get passwords, card tokens and service tokens. With ndots
// Docker keeps names without a dot to itself, and without a search domain no program adds one.
func TestNoNameOfAContainerLeavesTheComputer(t *testing.T) {
	outside := 0
	for _, file := range []string{"compose.stage1.yaml", "compose.stage2.yaml", "compose.stage3.yaml"} {
		for name, c := range config(t, file) {
			if _, ok := c.Networks["front"]; !ok {
				continue // the other networks are internal, and Docker asks nobody for them
			}
			outside++
			if !slices.Equal(c.DNSOptions, []string{"ndots:1"}) || !slices.Equal(c.DNSSearch, []string{"."}) {
				t.Errorf("%s: %s asks the DNS of the computer for other containers", file, name)
			}
		}
	}
	if outside < 9 {
		t.Errorf("only %d containers are in the front network", outside)
	}
}

// An alert sends somebody to the runbook, so the part that it names has to be there.
func TestEveryAlertHasAPageInTheRunbook(t *testing.T) {
	rules, err := os.ReadFile("prometheus/alerts.yml")
	if err != nil {
		t.Fatal(err)
	}
	runbook, err := os.ReadFile("../docs/RUNBOOK.md")
	if err != nil {
		t.Fatal(err)
	}
	headings := strings.ToLower(strings.ReplaceAll(string(runbook), " ", "-"))
	pages := regexp.MustCompile(`RUNBOOK\.md#([a-z-]+)`).FindAllSubmatch(rules, -1)
	if alerts := strings.Count(string(rules), "- alert:"); len(pages) != alerts {
		t.Errorf("%d alerts name %d pages", alerts, len(pages))
	}
	for _, page := range pages {
		if !strings.Contains(headings, "\n##-"+string(page[1])+"\n") {
			t.Errorf("the runbook has no part %s", page[1])
		}
	}
}

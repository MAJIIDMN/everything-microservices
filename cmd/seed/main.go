// Command seed fills a development shop with courses, an instructor and a learner. It only uses
// the HTTP API, so it works with every stage of the project.
package main

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/google/uuid"
)

//go:embed courses.yaml
var coursesYAML []byte

// Course has the field names of the contract, in the file and in the request.
type Course struct {
	Title       string   `yaml:"title" json:"title"`
	Summary     string   `yaml:"summary" json:"summary"`
	Description string   `yaml:"description" json:"description"`
	Category    string   `yaml:"category" json:"category"`
	Level       string   `yaml:"level" json:"level"`
	PriceMinor  int      `yaml:"price_minor" json:"price_minor"`
	Lessons     []Lesson `yaml:"lessons" json:"lessons"`
}

type Lesson struct {
	Title     string `yaml:"title" json:"title"`
	Body      string `yaml:"body" json:"body"`
	DurationS int    `yaml:"duration_s" json:"duration_s"`
}

func main() {
	url := os.Getenv("SEED_URL")
	if url == "" {
		url = "http://127.0.0.1:18080"
	}
	if err := seed(url, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

func readCourses() ([]Course, error) {
	var courses []Course
	err := yaml.UnmarshalWithOptions(coursesYAML, &courses, yaml.Strict())
	return courses, err
}

func seed(url string, out io.Writer) error {
	courses, err := readCourses()
	if err != nil {
		return err
	}
	instructor, learner := &client{url: url}, &client{url: url}
	instructorPassword, err := instructor.register("instructor@example.com", "Nadia Rahman", "instructor")
	if err != nil {
		return err
	}
	learnerPassword, err := learner.register("learner@example.com", "Sam Okoro", "learner")
	if err != nil {
		return err
	}
	// Printed before the rest: the accounts exist now, also when something below fails.
	fmt.Fprintf(out, "learner@example.com     %s\ninstructor@example.com  %s\n", learnerPassword, instructorPassword)

	var bought []string
	for _, course := range courses {
		var created struct{ ID string }
		if err := instructor.call("POST", "/instructor/courses", course, &created); err != nil {
			return fmt.Errorf("%s: %w", course.Title, err)
		}
		if err := instructor.call("POST", "/instructor/courses/"+created.ID+"/publish", nil, nil); err != nil {
			return fmt.Errorf("%s: %w", course.Title, err)
		}
		if course.Title == "Git without fear" || course.Title == "SQL joins, drawn" {
			bought = append(bought, created.ID)
		}
	}
	if err := learner.buy(bought); err != nil {
		return err
	}
	fmt.Fprintf(out, "%d courses at %s, the learner owns %d of them\n", len(courses), url, len(bought))
	return nil
}

// client is one signed-in user.
type client struct {
	url, token string
}

func (c *client) register(email, name, role string) (password string, err error) {
	password = rand.Text()
	var session struct {
		AccessToken string `json:"access_token"`
	}
	err = c.call("POST", "/auth/register",
		map[string]string{"email": email, "password": password, "display_name": name, "role": role}, &session)
	if err != nil {
		return "", fmt.Errorf("%s: %w%s", email, err, hint(err))
	}
	c.token = session.AccessToken
	return password, nil
}

// hint says what to do about an error that a newcomer meets.
func hint(err error) string {
	switch {
	case strings.Contains(err.Error(), "email_taken"):
		return `
A shop is seeded once, and the passwords are not stored. For a new and empty one:
  after make up:   make down && docker volume rm $(docker volume ls --quiet --filter name=everything-ms_)
  after make run:  make db-down db-up`
	case errors.Is(err, syscall.ECONNREFUSED):
		return "\nIs the shop running? `make up` or `make run` starts it."
	}
	return ""
}

// buy puts the courses into one order, pays, waits for them and finishes the first lesson.
func (c *client) buy(courseIDs []string) error {
	var cart struct {
		Total json.RawMessage `json:"total"`
	}
	for _, id := range courseIDs {
		if err := c.call("PUT", "/cart/items/"+id, nil, &cart); err != nil {
			return err
		}
	}
	var order struct{ ID, Status string }
	if err := c.call("POST", "/orders", map[string]any{"expected_total": cart.Total}, &order); err != nil {
		return err
	}
	if err := c.call("POST", "/orders/"+order.ID+"/payment", map[string]string{"payment_token": "tok_ok"}, nil); err != nil {
		return err
	}
	for range 40 {
		if err := c.call("GET", "/orders/"+order.ID, nil, &order); err != nil {
			return err
		}
		if order.Status == "completed" {
			return c.study(courseIDs[0])
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("the order is still %s after 10 seconds, does `make run-provider` run?", order.Status)
}

func (c *client) study(courseID string) error {
	var course struct{ Lessons []struct{ ID string } }
	if err := c.call("GET", "/library/"+courseID, nil, &course); err != nil {
		return err
	}
	return c.call("PUT", "/library/"+courseID+"/lessons/"+course.Lessons[0].ID+"/completion", nil, nil)
}

// call sends one request and reads the answer into result, unless it is nil.
func (c *client) call(method, path string, body, result any) error {
	var content bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&content).Encode(body); err != nil {
			return err
		}
	}
	request, err := http.NewRequest(method, c.url+"/v1"+path, &content)
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", uuid.NewString()) // only orders read it
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode > 299 {
		answer, _ := io.ReadAll(response.Body)
		return errors.New(string(answer))
	}
	if result == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(result)
}

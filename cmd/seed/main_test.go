package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAFailedSeedSaysWhatToDo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"code": "email_taken"}`)
	}))
	if err := seed(server.URL, io.Discard); err == nil || !strings.Contains(err.Error(), "make down &&") {
		t.Errorf("a second seed: %v", err)
	}
	server.Close()
	if err := seed(server.URL, io.Discard); err == nil || !strings.Contains(err.Error(), "Is the shop running?") {
		t.Errorf("without a shop: %v", err)
	}
}

func TestTheCoursesFitTheContract(t *testing.T) {
	courses, err := readCourses()
	if err != nil {
		t.Fatal(err)
	}
	if len(courses) == 0 {
		t.Fatal("no courses")
	}
	titles := map[string]bool{}
	for _, course := range courses {
		if titles[course.Title] || course.Title == "" || len(course.Title) > 120 {
			t.Errorf("title %q is repeated, empty or too long", course.Title)
		}
		titles[course.Title] = true
		if course.Summary == "" || len(course.Summary) > 300 || course.Description == "" {
			t.Errorf("%s: summary or description", course.Title)
		}
		if course.PriceMinor < 1 || course.PriceMinor > 100000 || len(course.Lessons) == 0 {
			t.Errorf("%s: cannot be published", course.Title)
		}
		for _, lesson := range course.Lessons {
			if lesson.Title == "" || lesson.Body == "" || lesson.DurationS < 60 {
				t.Errorf("%s: lesson %q is incomplete", course.Title, lesson.Title)
			}
		}
	}
}

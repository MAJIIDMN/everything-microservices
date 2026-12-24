package main

import "testing"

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

package app_test

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// course describes a course to put into the database. Empty fields get a usual value.
type course struct {
	ID, Slug, Title string
	Instructor      string // user id
	Summary         string
	Category        string
	Level           string
	Status          string
	Price           int
	Rating          float64
	Age             time.Duration // since it was published
	Lessons         []string      // titles
	LessonIDs       []string      // set by addCourse
}

func (s *shop) addInstructor(name string) string {
	s.t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	s.exec(`INSERT INTO users (id, email, password_hash, display_name, role, created_at)
		VALUES ($1, $2, '-', $3, 'instructor', now())`, id, id+"@example.com", name)
	return id
}

func (s *shop) addCourse(c course) course {
	s.t.Helper()
	c.ID = uuid.Must(uuid.NewV7()).String()
	c.Title = cmp.Or(c.Title, "Python basics")
	c.Slug = strings.ReplaceAll(strings.ToLower(c.Title), " ", "-") + c.ID[len(c.ID)-6:]
	c.Status = cmp.Or(c.Status, "published")
	c.Price = cmp.Or(c.Price, 4900)
	if c.Instructor == "" {
		c.Instructor = s.addInstructor("Grace")
	}
	if c.Lessons == nil {
		c.Lessons = []string{"Start", "Finish"}
	}
	var published *time.Time
	if c.Status != "draft" {
		at := s.clock.Now().Add(-c.Age)
		published = &at
	}
	var rating *float64
	if c.Rating != 0 {
		rating = &c.Rating
	}
	s.exec(`INSERT INTO courses (id, slug, instructor_id, instructor_name, category_id, title, summary, description, level,
			price_minor, currency, status, rating_avg, rating_count, published_at, updated_at)
		VALUES ($1, $2, $3, (SELECT display_name FROM users WHERE id = $3), (SELECT id FROM categories WHERE slug = $4), $5, $6, 'What you will learn', $7,
			$8, 'USD', $9, $10, CASE WHEN $10::numeric IS NULL THEN 0 ELSE 1 END, $11, $12)`,
		c.ID, c.Slug, c.Instructor, cmp.Or(c.Category, "programming"), c.Title, cmp.Or(c.Summary, "A course"),
		cmp.Or(c.Level, "beginner"), c.Price, c.Status, rating, published, s.clock.Now())
	// In the running application an event brings the copy.
	s.exec(`INSERT INTO recommendations.courses
		SELECT id, slug, title, summary, category, level, price_minor, currency, status, instructor_name, published_at, 1,
			rating_avg, rating_count, 0 FROM course_cards WHERE id = $1 AND status <> 'draft'`, c.ID)
	s.copyCourse(c)
	for i, title := range c.Lessons {
		id := uuid.Must(uuid.NewV7()).String()
		c.LessonIDs = append(c.LessonIDs, id)
		s.exec(`INSERT INTO lessons (id, course_id, position, title, body, duration_s) VALUES ($1, $2, $3, $4, $5, 60)`,
			id, c.ID, i+1, title, fmt.Sprint("Text of ", title))
	}
	return c
}

func (s *shop) setStatus(c course, status string) {
	s.t.Helper()
	s.exec("UPDATE catalog.courses SET status = $2 WHERE id = $1", c.ID, status)
	s.exec("UPDATE recommendations.courses SET status = $2 WHERE id = $1", c.ID, status)
	s.copyCourse(c)
}

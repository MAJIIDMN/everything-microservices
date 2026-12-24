package app_test

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func wantRecommended(c *client, query, strategy string, titles ...string) {
	c.t.Helper()
	answer := c.get("/v1/recommendations" + query).want(200)
	got := []string{}
	for _, title := range answer.each("items", "title") {
		got = append(got, title.(string))
	}
	if answer.at("strategy") != strategy || !slices.Equal(got, titles) {
		c.t.Errorf("got %v %v, want %s %v", answer.at("strategy"), got, strategy, titles)
	}
}

func nextTo(course course) string { return "?course_id=" + course.ID }

func TestANewShopRecommendsPopularCourses(t *testing.T) {
	s := newShop(t)
	guest := s.guest()
	wantRecommended(guest, "", "popular")
	s.addCourse(course{Title: "Older", Age: day})
	newer := s.addCourse(course{Title: "Newer"})
	s.addCourse(course{Title: "Draft", Status: "draft"})
	wantRecommended(guest, "", "popular", "Newer", "Older")
	wantRecommended(guest, nextTo(newer), "popular", "Older")
	wantRecommended(guest, "?course_id="+uuid.NewString(), "popular", "Newer", "Older")
}

func TestAPairBoughtTogetherRanksFirst(t *testing.T) {
	s := newShop(t)
	python, sql, bread := s.addCourse(course{Title: "Python"}), s.addCourse(course{Title: "SQL"}), s.addCourse(course{Title: "Bread"})
	s.own(s.signedIn("a", "learner"), python, bread)
	s.own(s.signedIn("b", "learner"), python, sql)
	s.own(s.signedIn("c", "learner"), python, sql)
	for _, name := range []string{"d", "e", "f"} {
		s.own(s.signedIn(name, "learner"), bread)
	}
	guest := s.guest()
	wantRecommended(guest, nextTo(python), "bought_together", "SQL", "Bread")
	wantRecommended(guest, nextTo(sql), "bought_together", "Python")
	wantRecommended(guest, nextTo(python)+"&limit=1", "bought_together", "SQL")
	// Without a course, a guest sees what sells best.
	wantRecommended(guest, "", "popular", "Bread", "Python", "SQL")
}

func TestOwnedCoursesAreLeftOut(t *testing.T) {
	s := newShop(t)
	python, sql, bread := s.addCourse(course{Title: "Python"}), s.addCourse(course{Title: "SQL"}), s.addCourse(course{Title: "Bread"})
	for _, name := range []string{"a", "b"} {
		s.own(s.signedIn(name, "learner"), python, sql, bread)
	}
	ada := s.signedIn("ada", "learner")
	s.own(ada, sql)
	wantRecommended(ada, nextTo(python), "bought_together", "Bread")
	wantRecommended(ada, "", "bought_together", "Python", "Bread")
	s.own(ada, python, bread)
	wantRecommended(ada, "", "popular")
}

func TestUnpaidRefundedAndWithdrawnCoursesDoNotCount(t *testing.T) {
	s := newShop(t)
	python, sql, bread := s.addCourse(course{Title: "Python"}), s.addCourse(course{Title: "SQL"}), s.addCourse(course{Title: "Bread"})
	buy(s.signedIn("ada", "learner"), python, sql)
	bob := s.signedIn("bob", "learner")
	order := s.own(bob, python, bread)
	guest := s.guest()
	wantRecommended(guest, nextTo(python), "bought_together", "Bread")
	s.exec("UPDATE courses SET status = 'withdrawn' WHERE id = $1", bread.ID)
	wantRecommended(guest, nextTo(python), "popular", "SQL")
	s.exec("UPDATE courses SET status = 'published' WHERE id = $1", bread.ID)
	askRefund(bob, order).want(202)
	wantRecommended(guest, nextTo(python), "popular", "Bread", "SQL")
	s.work()
	s.wait(time.Second)
	wantRecommended(guest, nextTo(python), "popular", "Bread", "SQL")
}

func TestAnInvalidTokenCountsAsAGuest(t *testing.T) {
	s := newShop(t)
	s.addCourse(course{Title: "Python"})
	guest := s.guest()
	guest.token = "expired"
	wantRecommended(guest, "", "popular", "Python")
}

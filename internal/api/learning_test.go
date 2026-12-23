package api_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

func review(c *client, course course, rating int, body string) response {
	c.t.Helper()
	return c.do("POST", "/v1/courses/"+course.ID+"/reviews", map[string]any{"rating": rating, "body": body})
}

func inLibrary(course course) string { return "/v1/library/" + course.ID }

func completion(course course, lessonID string) string {
	return inLibrary(course) + "/lessons/" + lessonID + "/completion"
}

func progress(completed, total int) map[string]any {
	return map[string]any{"completed_lessons": float64(completed), "total_lessons": float64(total)}
}

func TestTheLibraryHoldsBoughtCoursesNewestFirst(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	equal(t, ada.get("/v1/library").want(200).JSON, map[string]any{"items": []any{}, "next_cursor": nil})
	first, second, third := s.addCourse(course{Title: "First"}), s.addCourse(course{Title: "Second"}), s.addCourse(course{Title: "Third"})
	s.own(ada, first)
	s.own(ada, second, third) // granted at the same moment

	titles, target := []any{}, "/v1/library?limit=1"
	for range 3 {
		page := ada.get(target).want(200)
		titles = append(titles, page.each("items", "title")...)
		equal(t, page.at("items.0.progress"), any(progress(0, 2)))
		next, more := page.at("next_cursor").(string)
		equal(t, more, len(titles) < 3)
		target = "/v1/library?limit=1&cursor=" + next
	}
	equal(t, titles, []any{"Third", "Second", "First"})
}

func TestStudyingACourse(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{Lessons: []string{"One", "Two"}})
	s.own(ada, python)
	owned := ada.get(inLibrary(python)).want(200)
	equal(t, owned.each("lessons", "position"), []any{1.0, 2.0})
	equal(t, owned.each("lessons", "title"), []any{"One", "Two"})
	equal(t, owned.each("lessons", "body"), []any{"Text of One", "Text of Two"})
	equal(t, owned.each("lessons", "completed"), []any{false, false})
	equal(t, owned.at("own_review"), nil)

	second := completion(python, python.LessonIDs[1])
	for range 2 { // repeating it changes nothing
		equal(t, ada.do("PUT", second, nil).want(200).JSON, progress(1, 2))
	}
	owned = ada.get(inLibrary(python)).want(200)
	equal(t, owned.each("lessons", "completed"), []any{false, true})
	equal(t, owned.at("progress"), any(progress(1, 2)))
	equal(t, ada.get("/v1/library").at("items.0.progress"), any(progress(1, 2)))
	for range 2 {
		equal(t, ada.do("DELETE", second, nil).want(200).JSON, progress(0, 2))
	}
}

func TestProgressBelongsToOneLearner(t *testing.T) {
	s := newShop(t)
	python := s.addCourse(course{})
	ada, bob := s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	s.own(ada, python)
	s.own(bob, python)
	ada.do("PUT", completion(python, python.LessonIDs[0]), nil).want(200)
	equal(t, bob.get("/v1/library").at("items.0.progress"), any(progress(0, 2)))
	equal(t, bob.get(inLibrary(python)).each("lessons", "completed"), []any{false, false})
}

func TestCoursesAndLessonsOfOthersDoNotExist(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	mine, other := s.addCourse(course{}), s.addCourse(course{})
	s.own(ada, mine)
	ada.get(inLibrary(other)).wantProblem(404, "not_found")
	ada.get(inLibrary(course{ID: uuid.NewString()})).wantProblem(404, "not_found")
	ada.do("PUT", completion(other, other.LessonIDs[0]), nil).wantProblem(404, "not_found")
	ada.do("PUT", completion(mine, other.LessonIDs[0]), nil).wantProblem(404, "not_found")
	ada.do("DELETE", completion(mine, other.LessonIDs[0]), nil).wantProblem(404, "not_found")
}

func TestOwnersKeepAWithdrawnCourse(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	s.own(ada, python)
	s.exec("UPDATE courses SET status = 'withdrawn' WHERE id = $1", python.ID)
	ada.get(inLibrary(python)).want(200)
	review(ada, python, 5, "Good").want(201)
}

func TestARefundEmptiesTheLibrary(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := s.own(ada, python)
	askRefund(ada, order).want(202)
	ada.get(inLibrary(python)).want(200) // until the money is back
	s.work()
	s.wait(time.Second)
	equal(t, ada.get("/v1/library").at("items"), any([]any{}))
	ada.get(inLibrary(python)).wantProblem(404, "not_found")
	ada.do("PUT", completion(python, python.LessonIDs[0]), nil).wantProblem(404, "not_found")
	review(ada, python, 5, "Good").wantProblem(403, "forbidden")
}

func TestOnlyOwnersReviewACourse(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	review(ada, python, 5, "Good").wantProblem(403, "forbidden")
	review(ada, s.addCourse(course{Status: "draft"}), 5, "Good").wantProblem(404, "not_found")
	review(ada, course{ID: uuid.NewString()}, 5, "Good").wantProblem(404, "not_found")
	review(s.guest(), python, 5, "Good").wantProblem(401, "unauthenticated")
}

func TestAReviewChangesTheRatingAndIsWrittenOnce(t *testing.T) {
	s := newShop(t)
	python := s.addCourse(course{})
	ada, bob := s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	s.own(ada, python)
	s.own(bob, python)
	first := review(ada, python, 5, "Great").want(201)
	equal(t, []any{first.at("author_name"), first.at("rating")}, []any{"ada", 5.0})
	review(ada, python, 1, "Bad").wantProblem(409, "already_reviewed")
	equal(t, ada.get("/v1/courses/"+python.Slug).at("rating"), any(map[string]any{"average": 5.0, "count": 1.0}))

	second := review(bob, python, 2, "Meh").want(201)
	equal(t, ada.get("/v1/courses/"+python.Slug).at("rating"), any(map[string]any{"average": 3.5, "count": 2.0}))
	equal(t, ada.get(inLibrary(python)).at("own_review"), any(first.JSON))

	reviews := "/v1/courses/" + python.ID + "/reviews?limit=1"
	newest := s.guest().get(reviews).want(200)
	equal(t, newest.at("items"), any([]any{second.JSON}))
	older := s.guest().get(reviews + "&cursor=" + newest.at("next_cursor").(string)).want(200)
	equal(t, older.JSON, map[string]any{"items": []any{first.JSON}, "next_cursor": nil})
}

func TestParallelReviewsAllCount(t *testing.T) {
	s := newShop(t)
	python := s.addCourse(course{})
	var learners []*client
	for number := range 5 {
		learner := s.signedIn(fmt.Sprint("learner", number), "learner")
		s.own(learner, python)
		learners = append(learners, learner)
	}
	statuses := parallel(10, func(n int) int { return review(learners[n%5], python, n%5+1, "Good").Code })
	equal(t, statuses, map[int]int{201: 5, 409: 5})
	equal(t, s.guest().get("/v1/courses/"+python.Slug).at("rating"), any(map[string]any{"average": 3.0, "count": 5.0}))
}

func TestReviewsOfHiddenCoursesDoNotExist(t *testing.T) {
	s := newShop(t)
	for _, id := range []string{s.addCourse(course{Status: "draft"}).ID, uuid.NewString()} {
		s.guest().get("/v1/courses/"+id+"/reviews").wantProblem(404, "not_found")
	}
}

func TestAnEditKeepsTheProgress(t *testing.T) {
	s := newShop(t)
	grace, ada := s.signedIn("grace", "instructor"), s.signedIn("ada", "learner")
	python := s.addCourse(course{Instructor: grace.identity.UserID.String(), Lessons: []string{"One", "Two"}})
	s.own(ada, python)
	for _, lesson := range python.LessonIDs {
		ada.do("PUT", completion(python, lesson), nil).want(200)
	}

	target := "/v1/instructor/courses/" + python.ID
	saved := grace.get(target).want(200)
	body := map[string]any{"price_minor": 4900, "lessons": []any{
		map[string]any{"title": "New", "body": "New", "duration_s": 1},
		map[string]any{"id": python.LessonIDs[0], "title": "One", "body": "Text", "duration_s": 60},
	}}
	for _, name := range []string{"title", "summary", "description", "category", "level", "version"} {
		body[name] = saved.at(name)
	}
	grace.do("PUT", target, body).want(200)

	owned := ada.get(inLibrary(python)).want(200)
	equal(t, owned.each("lessons", "title"), []any{"New", "One"})
	equal(t, owned.each("lessons", "completed"), []any{false, true})
	equal(t, owned.at("progress"), any(progress(1, 2)))
}

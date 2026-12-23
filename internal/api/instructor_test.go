package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"strings"
	"testing"
)

const ownCourses = "/v1/instructor/courses"

// draftBody is a complete course. The changes replace fields.
func draftBody(changes map[string]any) map[string]any {
	body := map[string]any{
		"title":       "Python: the Basics",
		"summary":     "First steps",
		"description": "All about **Python**",
		"category":    "programming",
		"level":       "beginner",
		"price_minor": 4900,
		"lessons": []any{
			map[string]any{"title": "One", "body": "Text one", "duration_s": 60},
			map[string]any{"title": "Two", "body": "Text two", "duration_s": 90},
		},
	}
	maps.Copy(body, changes)
	return body
}

func draft(c *client, changes map[string]any) response {
	c.t.Helper()
	return c.do("POST", ownCourses, draftBody(changes)).want(201)
}

// updateBody turns an own course, as it was read, into the body of an update.
func updateBody(course response, changes map[string]any) map[string]any {
	body := map[string]any{"price_minor": course.at("price.amount_minor")}
	for _, name := range []string{"title", "summary", "description", "category", "level", "lessons", "version"} {
		body[name] = course.at(name)
	}
	maps.Copy(body, changes)
	return body
}

func ownURL(course response) string { return ownCourses + "/" + course.at("id").(string) }

func TestADraftKeepsWhatWasSent(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	course := draft(grace, nil)
	equal(t, []any{course.at("status"), course.at("version"), course.at("sales")}, []any{"draft", 1.0, 0.0})
	if slug := course.at("slug").(string); !strings.HasPrefix(slug, "python-the-basics-") {
		t.Errorf("slug %q", slug)
	}
	equal(t, course.at("price"), any(map[string]any{"amount_minor": 4900.0, "currency": "USD"}))
	equal(t, course.each("lessons", "title"), []any{"One", "Two"})
	equal(t, course.each("lessons", "body"), []any{"Text one", "Text two"})
	equal(t, course.each("lessons", "duration_s"), []any{60.0, 90.0})
	equal(t, grace.get(ownURL(course)).want(200).JSON, course.JSON)
}

func TestTwoCoursesMayShareATitle(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	if first := draft(grace, nil).at("slug"); draft(grace, nil).at("slug") == first {
		t.Errorf("two courses have the slug %v", first)
	}
	for title, prefix := range map[string]string{"日本語": "course-", "Café crème": "cafe-creme-"} {
		slug := draft(grace, map[string]any{"title": title}).at("slug").(string)
		if !strings.HasPrefix(slug, prefix) {
			t.Errorf("%s: slug %q", title, slug)
		}
	}
}

func TestADraftIsPublicAfterPublishing(t *testing.T) {
	s := newShop(t)
	grace, guest := s.signedIn("grace", "instructor"), s.guest()
	course := draft(grace, nil)
	page := "/v1/courses/" + course.at("slug").(string)
	guest.get(page).want(404)

	published := grace.do("POST", ownURL(course)+"/publish", nil).want(200)
	equal(t, published.at("status"), "published")
	equal(t, guest.get(page).want(200).at("title"), "Python: the Basics")
	again := grace.do("POST", ownURL(course)+"/publish", nil).want(200)
	equal(t, again.JSON, published.JSON)

	withdrawn := grace.do("POST", ownURL(course)+"/withdraw", nil).want(200)
	equal(t, withdrawn.at("status"), "withdrawn")
	guest.get(page).want(404)
	again = grace.do("POST", ownURL(course)+"/withdraw", nil).want(200)
	equal(t, again.JSON, withdrawn.JSON)
}

func TestPublishingListsWhatIsMissing(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	course := draft(grace, map[string]any{"lessons": []any{}, "price_minor": 0})
	answer := grace.do("POST", ownURL(course)+"/publish", nil).wantProblem(409, "course_not_publishable")
	answer.wantFields("lessons", "required", "price_minor", "required")
}

func TestStatusChangesThatMakeNoSense(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	url := ownURL(draft(grace, nil))
	grace.do("POST", url+"/withdraw", nil).wantProblem(409, "course_not_published")
	grace.do("POST", url+"/publish", nil).want(200)
	grace.do("POST", url+"/withdraw", nil).want(200)
	grace.do("POST", url+"/publish", nil).wantProblem(409, "course_not_publishable")
}

func TestAnUpdateReplacesTheContent(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	course := draft(grace, nil)
	one, two := course.at("lessons.0").(map[string]any), course.at("lessons.1")
	first := maps.Clone(one)
	first["title"] = "1st"
	lessons := []any{two, map[string]any{"title": "New", "body": "New text", "duration_s": 5}, first}
	updated := grace.do("PUT", ownURL(course), updateBody(course,
		map[string]any{"title": "Python 2", "category": "design", "lessons": lessons})).want(200)
	equal(t, []any{updated.at("title"), updated.at("category"), updated.at("version")}, []any{"Python 2", "design", 2.0})
	equal(t, updated.at("slug"), course.at("slug"))
	equal(t, updated.each("lessons", "title"), []any{"Two", "New", "1st"})
	equal(t, []any{updated.at("lessons.0"), updated.at("lessons.2.id")}, []any{two, one["id"]})
	equal(t, grace.get(ownURL(course)).JSON, updated.JSON)

	shorter := grace.do("PUT", ownURL(course), updateBody(updated, map[string]any{"lessons": []any{one}})).want(200)
	equal(t, shorter.at("lessons"), any([]any{one}))
}

func TestAStaleVersionConflicts(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	course := draft(grace, nil)
	grace.do("PUT", ownURL(course), updateBody(course, map[string]any{"title": "First"})).want(200)
	second := grace.do("PUT", ownURL(course), updateBody(course, map[string]any{"title": "Second"}))
	second.wantProblem(409, "version_conflict")
	equal(t, grace.get(ownURL(course)).at("title"), "First")
}

func TestOnlyOneOfParallelUpdatesWins(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	course := draft(grace, nil)
	statuses := parallel(6, func(n int) int {
		body := updateBody(course, map[string]any{"title": fmt.Sprint("Editor ", n)})
		return grace.do("PUT", ownURL(course), body).Code
	})
	equal(t, statuses, map[int]int{200: 1, 409: 5})
}

func TestAPublishedCourseStaysComplete(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	course := draft(grace, nil)
	published := grace.do("POST", ownURL(course)+"/publish", nil).want(200)
	answer := grace.do("PUT", ownURL(course), updateBody(published, map[string]any{"lessons": []any{}}))
	answer.wantProblem(409, "course_not_publishable").wantFields("lessons", "required")
	equal(t, grace.get(ownURL(course)).JSON, published.JSON)
}

func TestInvalidContentNamesTheField(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	lesson := func(name string, value any) map[string]any {
		changed := map[string]any{"title": "One", "body": "Text one", "duration_s": 60}
		changed[name] = value
		return map[string]any{"lessons": []any{changed}}
	}
	for _, test := range []struct {
		changes     map[string]any
		field, code string
	}{
		{map[string]any{"category": "unknown"}, "category", "unknown"},
		{map[string]any{"price_minor": 100001}, "price_minor", "too_large"},
		{map[string]any{"price_minor": "49"}, "price_minor", "invalid_format"},
		{map[string]any{"title": "a\x00b"}, "title", "invalid_format"},
		{lesson("id", "0193f0c2-7c1e-7b7e-9a57-0f7f6b1f2a11"), "lessons.0.id", "unknown"},
		{lesson("id", nil), "lessons.0.id", "invalid_format"},
		{lesson("duration_s", 1<<31), "lessons.0.duration_s", "too_large"},
		{lesson("surprise", 1), "lessons.0.surprise", "unknown_field"},
	} {
		answer := grace.do("POST", ownCourses, draftBody(test.changes)).wantProblem(422, "validation_failed")
		answer.wantFields(test.field, test.code)
	}
}

func TestOneLessonCannotBeSentTwice(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	course := draft(grace, nil)
	one := course.at("lessons.0")
	answer := grace.do("PUT", ownURL(course), updateBody(course, map[string]any{"lessons": []any{one, one}}))
	answer.want(422).wantFields("lessons.1.id", "repeated")
}

func TestALessonOfAnotherCourseIsUnknown(t *testing.T) {
	s := newShop(t)
	grace := s.signedIn("grace", "instructor")
	course := draft(grace, nil)
	foreign := draft(s.signedIn("alan", "instructor"), nil).at("lessons.0")
	answer := grace.do("PUT", ownURL(course), updateBody(course, map[string]any{"lessons": []any{foreign}}))
	answer.want(422).wantFields("lessons.0.id", "unknown")
}

func TestTheLargestCourseFits(t *testing.T) {
	s := newShop(t)
	grace := s.signedIn("grace", "instructor")
	lessons := make([]any, 100)
	for i := range lessons {
		lessons[i] = map[string]any{"title": "Long", "body": strings.Repeat("a", 50_000), "duration_s": 1}
	}
	body, err := json.Marshal(draftBody(map[string]any{"lessons": lessons}))
	if err != nil {
		t.Fatal(err)
	}
	// Without the check against the contract, which is slow for 5 MB.
	request := httptest.NewRequest("POST", ownCourses, bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+grace.token)
	answer := httptest.NewRecorder()
	s.handler.ServeHTTP(answer, request)
	equal(t, answer.Code, 201)
}

func TestAForeignCourseAnswers404(t *testing.T) {
	s := newShop(t)
	grace, alan := s.signedIn("grace", "instructor"), s.signedIn("alan", "instructor")
	course := draft(grace, nil)
	url := ownURL(course)
	alan.get(url).wantProblem(404, "not_found")
	alan.do("PUT", url, updateBody(course, nil)).wantProblem(404, "not_found")
	alan.do("POST", url+"/publish", nil).wantProblem(404, "not_found")
	alan.do("POST", url+"/withdraw", nil).wantProblem(404, "not_found")
	equal(t, alan.get(ownCourses).each("items", "id"), []any{})
	equal(t, grace.get(url).JSON, course.JSON)
}

func TestLearnersAndGuestsStayOut(t *testing.T) {
	s := newShop(t)
	s.guest().get(ownCourses).wantProblem(401, "unauthenticated")
	learner := s.signedIn("ada", "learner")
	learner.get(ownCourses).wantProblem(403, "forbidden")
	learner.do("POST", ownCourses, draftBody(nil)).wantProblem(403, "forbidden")
}

func TestOwnCoursesNewestFirstInPages(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	for n := range 3 {
		draft(grace, map[string]any{"title": fmt.Sprint("Course ", n)})
	}
	first := grace.get(ownCourses + "?limit=2").want(200)
	equal(t, first.each("items", "title"), []any{"Course 2", "Course 1"})
	equal(t, first.each("items.0.lessons", "title"), []any{"One", "Two"})
	second := grace.get(ownCourses + "?limit=2&cursor=" + first.at("next_cursor").(string)).want(200)
	equal(t, second.each("items", "title"), []any{"Course 0"})
	equal(t, second.at("next_cursor"), nil)
}

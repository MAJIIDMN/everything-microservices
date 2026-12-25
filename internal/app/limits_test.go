package app_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// What one client may use up. Everybody can register, so everybody can send all of this.

// largeCourse is a draft with about this many MiB of text.
func largeCourse(t *testing.T, mib int) []byte {
	t.Helper()
	lessons := make([]any, 100)
	for i := range lessons {
		// Four bytes for each character, which the contract counts as one.
		lessons[i] = map[string]any{"title": "Long", "body": strings.Repeat("😀", mib<<20/400), "duration_s": 1}
	}
	body, err := json.Marshal(draftBody(map[string]any{"lessons": lessons}))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// plain sends a request without the check against the contract, which is slow for many MiB.
func (c *client) plain(method, target string, body []byte) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+c.token)
	answer := httptest.NewRecorder()
	c.handler.ServeHTTP(answer, request)
	return answer
}

func TestACourseLargerThan8MiBIsRefused(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	equal(t, grace.plain("POST", ownCourses, largeCourse(t, 7)).Code, 201)
	answer := grace.plain("POST", ownCourses, largeCourse(t, 9))
	if answer.Code != 422 || !strings.Contains(answer.Body.String(), "too_large") {
		t.Errorf("got %d %.200s", answer.Code, answer.Body)
	}
}

// The answer to a mistake leaves after the gate in front of the handler has let the next request in. A slow
// reader keeps it in memory for a minute, so it has to be small whatever the request was.
func TestAnAnswerAboutManyMistakesIsShort(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	var many strings.Builder
	for i := range 200_000 {
		fmt.Fprintf(&many, `"%d":1,`, i)
	}
	for name, body := range map[string]string{
		"many unknown fields": "{" + many.String() + `"x":1}`,
		"a long unknown name": `{"` + strings.Repeat("😀", 1<<20) + `":1}`,
	} {
		answer := grace.plain("POST", ownCourses, []byte(body))
		if answer.Code != 422 || !strings.Contains(answer.Body.String(), "unknown_field") {
			t.Errorf("%s: got %d %.200s", name, answer.Code, answer.Body)
		}
		if size := answer.Body.Len(); size > 64<<10 {
			t.Errorf("%s: the answer has %d bytes", name, size)
		}
	}
}

// Fifty courses of 8 MiB would be 400 MiB in the memory of the core, for one request.
func TestAPageOfLargeCoursesIsShorter(t *testing.T) {
	grace := newShop(t).signedIn("grace", "instructor")
	want := []string{}
	for range 3 {
		var created struct{ ID string }
		if err := json.Unmarshal(grace.plain("POST", ownCourses, largeCourse(t, 5)).Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		want = append([]string{created.ID}, want...)
	}
	small := draft(grace, nil).at("id").(string)
	want = append([]string{small}, want...)

	got := []string{}
	for target, pages := ownCourses+"?limit=50", 0; target != "" && pages < 10; pages++ {
		answer := grace.plain("GET", target, nil)
		if size := answer.Body.Len(); size > 9<<20 {
			t.Errorf("a page has %d MiB", size>>20)
		}
		var page struct {
			Items      []struct{ ID string }
			NextCursor *string `json:"next_cursor"`
		}
		if err := json.Unmarshal(answer.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			got = append(got, item.ID)
		}
		target = ""
		if page.NextCursor != nil {
			target = ownCourses + "?limit=50&cursor=" + *page.NextCursor
		}
	}
	equal(t, got, want) // nothing is missing and nothing comes twice
}

// The events of an order list its courses, and the broker takes no event over 1 MB. Such an order
// would be paid and never delivered.
func TestACartHoldsUpTo100Courses(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	first, second := s.addCourse(course{}), s.addCourse(course{})
	fillCart(ada, first)
	s.exec("INSERT INTO cart_items (user_id, course_id, added_at) SELECT $1, gen_random_uuid(), now() FROM generate_series(1, 99)", ada.identity.UserID)
	ada.do("PUT", inCart(second.ID), nil).wantProblem(409, "cart_full")
	fillCart(ada, first) // it is there already, so nothing changes
	s.exec("DELETE FROM cart_items WHERE course_id <> $1", first.ID)
	fillCart(ada, second)
}

// The provider names its charges and events. PostgreSQL cannot index a name of more than 2.7 KB.
func TestAReportWithAHugeIDIsRefused(t *testing.T) {
	s := newShop(t)
	var random strings.Builder // a repeated character would be compressed
	for range 200 {
		random.WriteString(uuid.NewString())
	}
	for _, field := range []string{"id", "charge_id"} {
		report := event("ch_1", "charge.captured", 1)
		report[field] = random.String()
		s.webhook(report).want(422).wantFields(field, "too_long")
	}
}

// Five guesses per account do not stop somebody who tries one common password on many accounts. A
// correct password is no guess, however many people share an address.
func TestGuessingAtManyAccountsIsLimited(t *testing.T) {
	s := newShop(t)
	s.signUp("ada@example.com", "learner")
	guest := s.guest()
	for round := range 9 { // hashing them all at once would take longer than a request may
		guesses := parallel(11, func(n int) int {
			return login(guest, fmt.Sprintf("nobody%d@example.com", 100*round+n), "a common password").Code
		})
		equal(t, guesses, map[int]int{401: 11})
	}
	login(guest, "ada@example.com", password).want(200)
	login(guest, "ada@example.com", password).want(200)
	login(guest, "nobody@example.com", "a common password").wantProblem(401, "invalid_credentials") // the 100th
	refused := login(guest, "somebody@example.com", "a common password").wantProblem(429, "rate_limited")
	if refused.Header().Get("Retry-After") == "" {
		t.Error("it does not say when to try again")
	}
	login(guest, "ada@example.com", password).wantProblem(429, "rate_limited")
	s.wait(15 * time.Minute)
	login(guest, "ada@example.com", password).want(200)
}

package api_test

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

const day = 24 * time.Hour

// titles asks for courses and returns their titles. The query is made of names and values.
func titles(c *client, query ...string) []any {
	c.t.Helper()
	return c.get("/v1/courses"+search(query...)).want(200).each("items", "title")
}

func search(pairs ...string) string {
	values := url.Values{}
	for i := 0; i < len(pairs); i += 2 {
		values.Set(pairs[i], pairs[i+1])
	}
	return "?" + values.Encode()
}

func TestCategoriesAreThereFromTheStart(t *testing.T) {
	answer := newShop(t).guest().get("/v1/categories").want(200)
	names := answer.each("items", "name")
	if !slices.Contains(names, any("Programming")) || !slices.Contains(answer.each("items", "slug"), any("programming")) {
		t.Errorf("no programming in %v", answer.JSON)
	}
	if !slices.IsSortedFunc(names, func(a, b any) int { return strings.Compare(a.(string), b.(string)) }) {
		t.Errorf("not sorted: %v", names)
	}
}

func TestACardShowsWhatTheContractPromises(t *testing.T) {
	s := newShop(t)
	c := s.addCourse(course{Title: "Python basics", Instructor: s.addInstructor("Grace")})
	equal(t, s.guest().get("/v1/courses").want(200).JSON, map[string]any{
		"items": []any{map[string]any{
			"id":              c.ID,
			"slug":            c.Slug,
			"title":           "Python basics",
			"summary":         "A course",
			"category":        "programming",
			"level":           "beginner",
			"price":           map[string]any{"amount_minor": 4900.0, "currency": "USD"},
			"rating":          map[string]any{"average": nil, "count": 0.0},
			"instructor_name": "Grace",
		}},
		"next_cursor": nil,
	})
}

func TestOnlyPublishedCoursesAreListed(t *testing.T) {
	s := newShop(t)
	s.addCourse(course{Title: "Draft", Status: "draft"})
	s.addCourse(course{Title: "Withdrawn", Status: "withdrawn"})
	s.addCourse(course{Title: "Published"})
	for _, sort := range []string{"newest", "rating", "price_asc", "price_desc"} {
		equal(t, titles(s.guest(), "sort", sort), []any{"Published"})
	}
	s.addCourse(course{Title: "Published draft", Status: "draft"})
	equal(t, titles(s.guest(), "sort", "relevance", "q", "published"), []any{"Published"})
}

func TestFilterByCategoryLevelAndPrice(t *testing.T) {
	s := newShop(t)
	c := s.guest()
	s.addCourse(course{Title: "Bread A", Category: "design", Level: "beginner", Price: 1000})
	s.addCourse(course{Title: "Bread B", Category: "programming", Level: "advanced", Price: 2000})
	s.addCourse(course{Title: "Bread C", Category: "programming", Level: "beginner", Price: 3000})
	// Each order is a query of its own, so each one has to filter.
	for _, sort := range []string{"newest", "rating", "price_asc", "price_desc", "relevance"} {
		equal(t, titles(c, "q", "bread", "sort", sort, "category", "design"), []any{"Bread A"})
		equal(t, titles(c, "q", "bread", "sort", sort, "category", "unknown"), []any{})
		equal(t, titles(c, "q", "bread", "sort", sort, "level", "advanced"), []any{"Bread B"})
		equal(t, titles(c, "q", "bread", "sort", sort, "max_price_minor", "1000"), []any{"Bread A"})
		equal(t, titles(c, "q", "bread", "sort", sort, "category", "programming", "level", "beginner",
			"max_price_minor", "9999"), []any{"Bread C"})
		equal(t, titles(c, "q", "butter", "sort", sort), []any{})
	}
	equal(t, titles(c, "max_price_minor", "2000", "sort", "price_asc"), []any{"Bread A", "Bread B"})
	for _, price := range []string{"2147483648", "1208925819614629174706176"} {
		equal(t, titles(c, "max_price_minor", price, "sort", "price_asc"), []any{"Bread A", "Bread B", "Bread C"})
	}
}

func TestSearchFindsWordFormsInTitleAndSummary(t *testing.T) {
	s := newShop(t)
	s.addCourse(course{Title: "Cooking", Summary: "Learn to bake"})
	s.addCourse(course{Title: "Baking bread"})
	s.addCourse(course{Title: "Knitting"})
	equal(t, titles(s.guest(), "q", "baking"), []any{"Baking bread", "Cooking"})
	equal(t, titles(s.guest(), "q", "nothing like this"), []any{})
}

func TestSearchSurvivesOperatorsAndOddInput(t *testing.T) {
	s := newShop(t)
	c := s.guest()
	s.addCourse(course{Title: "Baking bread"})
	for _, q := range []string{`"`, "a & | ! (", "'; --", "%", "   ", "the", "🥖"} {
		equal(t, titles(c, "q", q), []any{})
	}
	for _, target := range []string{"q=a%00b", "q=%ff", "category=%ff", "q=a;b", "q=%zz"} {
		c.get("/v1/courses?"+target).wantProblem(422, "validation_failed")
	}
	c.get("/v1/courses/%ff").wantProblem(422, "validation_failed").wantFields("slug", "invalid_format")
}

func TestSortOrders(t *testing.T) {
	s := newShop(t)
	c := s.guest()
	s.addCourse(course{Title: "Old cheap good", Age: 3 * day, Price: 100, Rating: 4.5})
	s.addCourse(course{Title: "New dear unrated", Age: day, Price: 900})
	s.addCourse(course{Title: "Mid mid poor", Age: 2 * day, Price: 500, Rating: 2})
	newest := []any{"New dear unrated", "Mid mid poor", "Old cheap good"}
	reversed := []any{"Old cheap good", "Mid mid poor", "New dear unrated"}
	equal(t, titles(c), newest)
	equal(t, titles(c, "sort", "newest"), newest)
	equal(t, titles(c, "sort", "price_asc"), reversed)
	equal(t, titles(c, "sort", "price_desc"), newest)
	equal(t, titles(c, "sort", "rating"), reversed)
	equal(t, c.get("/v1/courses?sort=rating").at("items.0.rating"), any(map[string]any{"average": 4.5, "count": 1.0}))
}

func TestRelevancePrefersTheTitleAndNeedsASearch(t *testing.T) {
	s := newShop(t)
	s.addCourse(course{Title: "Cooking", Summary: "Also some bread", Age: day})
	s.addCourse(course{Title: "Bread", Summary: "All of it", Age: 2 * day})
	equal(t, titles(s.guest(), "q", "bread", "sort", "relevance"), []any{"Bread", "Cooking"})
	equal(t, titles(s.guest(), "sort", "relevance"), []any{"Cooking", "Bread"})
}

func TestPagesNeitherRepeatNorSkipEqualCourses(t *testing.T) {
	s := newShop(t)
	instructor := s.addInstructor("Grace")
	ratings := []float64{4, 4, 4, 0, 0, 3, 3}
	prices := []int{500, 500, 500, 500, 500, 100, 900}
	for n := range 7 {
		s.addCourse(course{Title: fmt.Sprint("Bread ", n), Instructor: instructor, Price: prices[n], Rating: ratings[n]})
	}
	s.exec("UPDATE courses SET published_at = '2027-01-05T10:15:30.123456Z' WHERE price_minor = 500")
	for _, sort := range []string{"newest", "rating", "price_asc", "price_desc", "relevance"} {
		t.Run(sort, func(t *testing.T) {
			c := s.guest()
			everything := titles(c, "q", "bread", "sort", sort)
			equal(t, len(everything), 7)
			seen := []any{}
			query := []string{"q", "bread", "sort", sort, "limit", "2"}
			for range 3 {
				page := c.get("/v1/courses" + search(query...)).want(200)
				seen = append(seen, page.each("items", "title")...)
				query = append(query, "cursor", page.at("next_cursor").(string))
			}
			last := c.get("/v1/courses" + search(query...)).want(200)
			equal(t, last.at("next_cursor"), nil)
			equal(t, append(seen, last.each("items", "title")...), everything)
		})
	}
}

func TestACursorOnlyFitsItsOwnSort(t *testing.T) {
	s := newShop(t)
	c := s.guest()
	s.addCourse(course{Title: "A"})
	s.addCourse(course{Title: "B"})
	cursor := c.get("/v1/courses?limit=1").at("next_cursor").(string)
	encode := func(text string) string { return base64.RawURLEncoding.EncodeToString([]byte(text)) }
	const id = `"0193f0c2-7c1e-7b7e-9a57-0f7f6b1f2a11"`
	for _, query := range [][]string{
		{"cursor", cursor, "sort", "price_asc"},
		{"cursor", "nonsense"},
		{"cursor", "🥖"},
		{"cursor", ""},
		{"cursor", encode("null")},
		{"cursor", encode(strings.Repeat("[", 20_000))},
		{"cursor", encode(`["newest", "yesterday", ` + id + `]`)},
		{"cursor", encode(`["newest", "2027-01-05T10:15:30Z", "x"]`)},
		{"cursor", encode(`["rating", "NaN", ` + id + `]`), "sort", "rating"},
		{"cursor", encode(`["rating", "9", ` + id + `]`), "sort", "rating"},
		{"cursor", encode(`["price_asc", "2147483648", ` + id + `]`), "sort", "price_asc"},
		{"cursor", encode(`["relevance", "-1", ` + id + `]`), "sort", "relevance", "q", "a"},
	} {
		c.get("/v1/courses"+search(query...)).want(422).wantFields("cursor", "invalid_format")
	}
}

func TestACoursePageOutlinesTheLessons(t *testing.T) {
	s := newShop(t)
	c := s.addCourse(course{Lessons: []string{"One", "Two"}})
	page := s.guest().get("/v1/courses/" + c.Slug).want(200)
	equal(t, page.at("description"), "What you will learn")
	equal(t, page.each("lessons", "position"), []any{1.0, 2.0})
	equal(t, page.each("lessons", "title"), []any{"One", "Two"})
	if strings.Contains(page.Body.String(), "Text of One") {
		t.Error("the page gives away the text of a lesson")
	}
	if at := page.at("published_at").(string); !strings.HasSuffix(at, "Z") {
		t.Errorf("published_at %q is not in UTC", at)
	}
}

func TestDraftsWithdrawnAndUnknownCoursesAnswer404(t *testing.T) {
	s := newShop(t)
	for _, slug := range []string{
		s.addCourse(course{Status: "draft"}).Slug,
		s.addCourse(course{Status: "withdrawn"}).Slug,
		"unknown",
	} {
		s.guest().get("/v1/courses/"+slug).wantProblem(404, "not_found")
	}
}

package stage3

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

const recommendations = "/v1/recommendations"

// share sends a part of the requests for recommendations to the service, and waits until the gateway
// has read its new route.
func share(t *testing.T, base, percent string) {
	t.Helper()
	compose(t, "run", "--rm", "operator", "cutover", "recommendations", percent)
	time.Sleep(3 * time.Second) // the gateway looks at its files every two seconds at most
	if status, _ := ask(t, "GET", base+recommendations, ""); status != 200 {
		t.Fatalf("with a share of %s %% the answer is %d", percent, status)
	}
}

// answered counts the requests that the service has answered so far.
func answered(t *testing.T) int {
	t.Helper()
	return strings.Count(compose(t, "logs", "--no-log-prefix", "recommendations"), `"route":"GET `+recommendations+`"`)
}

// The requests move in parts, and none of them fails.
func TestRecommendationsMoveInParts(t *testing.T) {
	base := gateway(t)
	t.Cleanup(func() { share(t, base, "0") })
	const requests = 200
	for _, step := range []struct {
		percent       string
		atLeast, most int
	}{{"10", 10, 40}, {"50", 80, 120}, {"100", requests, requests}, {"0", 0, 0}} {
		share(t, base, step.percent)
		before := answered(t)
		for range requests {
			if status, _ := ask(t, "GET", base+recommendations, ""); status != 200 {
				t.Errorf("%s %%: the answer is %d", step.percent, status)
			}
		}
		if got := answered(t) - before; got < step.atLeast || got > step.most {
			t.Errorf("%s %%: the service has answered %d of %d", step.percent, got, requests)
		}
	}
}

// After new routes the gateway takes every core for healthy until it has looked, also the second one that
// is not there. Those who ask in that second must not notice.
func TestNewRoutesFailNobody(t *testing.T) {
	base := gateway(t)
	t.Cleanup(func() { share(t, base, "0") })
	var asking sync.WaitGroup
	defer asking.Wait()
	done := make(chan struct{})
	defer close(done)
	for i := range 6 {
		path := []string{"/v1/categories", recommendations}[i%2]
		asking.Go(func() {
			answers := map[int]int{} // by status
			for {
				select {
				case <-done:
					if path == recommendations {
						delete(answers, 504) // somebody was there, but slower than the 200 ms that the gateway allows
					}
					if len(answers) != 1 || answers[200] == 0 {
						t.Errorf("%s answers %v, want only 200", path, answers)
					}
					return
				default:
				}
				response, err := http.Get(base + path)
				if err != nil {
					t.Error(err)
					continue
				}
				_, _ = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
				answers[response.StatusCode]++
			}
		})
	}
	for _, percent := range []string{"40", "50", "60", "50", "40"} {
		share(t, base, percent)
	}
}

// The service is stopped, and then it hangs, which is worse because it still takes connections. The
// gateway gives up after 300 ms, and the rest of the shop does not notice.
func TestTheShopLivesWithoutRecommendations(t *testing.T) {
	base := gateway(t)
	share(t, base, "100")
	t.Cleanup(func() { share(t, base, "0") })
	learner, instructor := register(t, base, "learner"), register(t, base, "instructor")
	course := instructor.course()
	slug := learner.want(200, "GET", "/v1/courses?q=map", nil)["items"].([]any)[0].(map[string]any)["slug"].(string)

	for _, outage := range []struct{ breaks, repairs []string }{
		{[]string{"stop", "recommendations"}, []string{"up", "--detach", "--wait", "--no-deps", "recommendations"}},
		{[]string{"pause", "recommendations"}, []string{"unpause", "recommendations"}},
	} {
		what := outage.breaks[0]
		if status, _ := ask(t, "GET", base+recommendations, ""); status != 200 {
			t.Fatalf("before %s the answer is %d", what, status)
		}
		compose(t, outage.breaks...)
		for range 5 {
			started := time.Now()
			status, _ := ask(t, "GET", base+recommendations+"?course_id="+course, "")
			if took := time.Since(started); status < 500 || took > 450*time.Millisecond { // with some time for the test itself
				t.Errorf("after %s the answer is %d and takes %s", what, status, took)
			}
		}
		within(t, 2*time.Second, "a course page after "+what, func() {
			for _, path := range []string{"/courses/" + slug, "/v1/courses/" + slug, "/v1/courses/" + course + "/reviews", "/v1/cart"} {
				learner.want(200, http.MethodGet, path, nil)
			}
		})
		compose(t, outage.repairs...)
	}

	// Purchases go on as well, and the service hears of them later.
	compose(t, "stop", "recommendations")
	order := learner.order(course)
	learner.want(202, "POST", order+"/payment", card)
	learner.sees(order, "completed captured")
	compose(t, "up", "--detach", "--wait", "--no-deps", "recommendations")
	for started := time.Now(); ; time.Sleep(200 * time.Millisecond) {
		items := learner.want(200, "GET", recommendations+"?limit=12", nil)["items"].([]any)
		owned := false
		for _, item := range items {
			owned = owned || item.(map[string]any)["id"] == course
		}
		if !owned { // the service leaves out what the learner has bought
			break
		}
		if time.Since(started) > 10*time.Second {
			t.Fatal("the service did not catch up")
		}
	}
	compose(t, "run", "--rm", "operator", "audit")
}

package api_test

import (
	"context"
	"testing"
	"time"
)

func offlineClient(t *testing.T) *client {
	return &client{t: t, handler: offline(t)}
}

func TestHealthNeedsNoDatabase(t *testing.T) {
	equal(t, offlineClient(t).get("/healthz").want(200).at("status"), "ok")
}

func TestNotReadyWithoutADatabase(t *testing.T) {
	answer := offlineClient(t).get("/readyz").wantProblem(503, "service_unavailable")
	equal(t, answer.Header().Get("Content-Type"), "application/problem+json")
	equal(t, answer.Header().Get("Retry-After"), "5")
}

func TestErrorsAreProblemDocumentsWithTheRequestID(t *testing.T) {
	answer := offlineClient(t).get("/nowhere").wantProblem(404, "not_found")
	if id := answer.Header().Get("X-Request-Id"); id == "" || answer.JSON["request_id"] != id {
		t.Errorf("header %q, body %v", id, answer.JSON["request_id"])
	}
}

func TestWrongMethodNamesTheRightOnes(t *testing.T) {
	answer := offlineClient(t).do("POST", "/healthz", nil).wantProblem(405, "method_not_allowed")
	equal(t, answer.Header().Get("Allow"), "GET, HEAD")
}

func TestReadyWithPostgreSQL(t *testing.T) {
	newShop(t).guest().get("/readyz").want(200)
}

func TestAFullPoolAnswers503(t *testing.T) {
	needsPostgres(t)
	pool := openPool(t, databaseURL, 1)
	busy, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Release()
	app := newAPI(pool)
	app.Timeout = 100 * time.Millisecond
	c := &client{t: t, handler: app.Handler()}
	c.get("/readyz").wantProblem(503, "service_unavailable")
}

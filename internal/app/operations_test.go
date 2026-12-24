package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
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

func TestReadyWithPostgreSQLAndTheBroker(t *testing.T) {
	s := newShop(t)
	guest := s.guest()
	guest.get("/readyz").want(200)
	s.broker.Cut()
	guest.get("/readyz").wantProblem(503, "service_unavailable")
	guest.get("/v1/courses").want(200) // it is a report only, requests go on
	s.broker.Restore()
	s.awaitBroker()
}

func TestAWaitThatIsTooLongAnswers503(t *testing.T) {
	s := newShop(t)
	tx, err := s.db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(context.Background(), "LOCK TABLE categories"); err != nil {
		t.Fatal(err)
	}
	s.start(app.Options{RequestTimeout: 100 * time.Millisecond})
	s.guest().get("/v1/categories").wantProblem(503, "service_unavailable")
}

// Package api is the HTTP layer. It implements contracts/openapi.yaml: it reads requests, finds
// out who is calling, asks the service and writes the answer.
package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

// A request that waits longer than this, for example for a database connection, answers 503.
const defaultTimeout = 10 * time.Second

type API struct {
	Service *service.Service
	Tokens  auth.Tokens
	Log     *slog.Logger
	Timeout time.Duration // of one request, 10 seconds when it is 0
}

type route struct {
	pattern string
	handle  handlerFunc
}

// handlerFunc is an http.HandlerFunc that may fail. Handler turns the error into an answer, so
// no handler has to write one itself.
type handlerFunc func(w http.ResponseWriter, r *http.Request) error

func (a *API) routes() []route {
	return []route{
		{"POST /v1/auth/register", a.register},
		{"POST /v1/auth/login", a.login},
		{"POST /v1/auth/refresh", a.refresh},
		{"POST /v1/auth/logout", a.logout},
		{"GET /v1/me", a.signedIn(a.me)},

		{"GET /v1/categories", a.categories},
		{"GET /v1/courses", a.courses},
		{"GET /v1/courses/{slug}", a.course},

		{"GET /v1/instructor/courses", a.instructor(a.ownCourses)},
		{"POST /v1/instructor/courses", a.instructor(a.createCourse)},
		{"GET /v1/instructor/courses/{course_id}", a.instructor(a.ownCourse)},
		{"PUT /v1/instructor/courses/{course_id}", a.instructor(a.updateCourse)},
		{"POST /v1/instructor/courses/{course_id}/publish", a.instructor(a.publishCourse)},
		{"POST /v1/instructor/courses/{course_id}/withdraw", a.instructor(a.withdrawCourse)},

		{"GET /v1/cart", a.signedIn(a.cart)},
		{"PUT /v1/cart/items/{course_id}", a.signedIn(a.addToCart)},
		{"DELETE /v1/cart/items/{course_id}", a.signedIn(a.removeFromCart)},
		{"GET /v1/orders", a.signedIn(a.orders)},
		{"POST /v1/orders", a.signedIn(a.createOrder)},
		{"GET /v1/orders/{order_id}", a.signedIn(a.order)},
		{"POST /v1/orders/{order_id}/payment", a.signedIn(a.pay)},
		{"POST /v1/orders/{order_id}/cancel", a.signedIn(a.cancelOrder)},
		{"POST /v1/orders/{order_id}/refund", a.signedIn(a.refundOrder)},
		{"POST /v1/payments/webhook", a.webhook},

		{"GET /v1/courses/{course_id}/reviews", a.reviews},
		{"POST /v1/courses/{course_id}/reviews", a.signedIn(a.createReview)},
		{"GET /v1/library", a.signedIn(a.library)},
		{"GET /v1/library/{course_id}", a.signedIn(a.ownedCourse)},
		{"PUT /v1/library/{course_id}/lessons/{lesson_id}/completion", a.signedIn(a.completeLesson)},
		{"DELETE /v1/library/{course_id}/lessons/{lesson_id}/completion", a.signedIn(a.reopenLesson)},
		{"GET /v1/recommendations", a.recommendations},

		{"GET /healthz", a.health},
		{"GET /readyz", a.ready},
		{"GET /openapi.yaml", a.contract},
	}
}

// Patterns lists the routes, for the comparison with the contract.
func (a *API) Patterns() []string {
	var patterns []string
	for _, route := range a.routes() {
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

// Handler returns the whole application as one http.Handler.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, route := range a.routes() {
		mux.HandleFunc(route.pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := route.handle(w, r); err != nil {
				a.writeError(w, r, err)
			}
		})
	}
	return a.middleware(mux)
}

func reply(w http.ResponseWriter, status int, body any) error {
	content, err := json.Marshal(body)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(content) // it fails only when the client is gone
	return nil
}

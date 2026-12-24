package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

type answer struct {
	status int
	title  string
}

var answers = map[problem.Code]answer{
	problem.Unauthenticated:      {401, "Not signed in"},
	problem.InvalidCredentials:   {401, "Wrong email or password"},
	problem.Forbidden:            {403, "Not allowed"},
	problem.NotFound:             {404, "Not found"},
	problem.MethodNotAllowed:     {405, "Method not allowed"},
	problem.EmailTaken:           {409, "This email has an account"},
	problem.CourseUnavailable:    {409, "This course is no longer for sale"},
	problem.AlreadyEnrolled:      {409, "This course is in your library"},
	problem.AlreadyReviewed:      {409, "You reviewed this course"},
	problem.CartEmpty:            {409, "The cart is empty"},
	problem.CartFull:             {409, "The cart is full"},
	problem.PriceChanged:         {409, "The price has changed"},
	problem.OrderAlreadyPaid:     {409, "This order is paid"},
	problem.PaymentInProgress:    {409, "A payment is in progress"},
	problem.OrderNotPayable:      {409, "This order can no longer be paid"},
	problem.RefundNotAllowed:     {409, "This order cannot be refunded"},
	problem.CourseNotPublishable: {409, "This course cannot be on sale"},
	problem.CourseNotPublished:   {409, "This course was never on sale"},
	problem.VersionConflict:      {409, "Somebody else saved this course"},
	problem.ValidationFailed:     {422, "Invalid input"},
	problem.IdempotencyKeyReused: {422, "This key belongs to another request"},
	problem.RateLimited:          {429, "Too many attempts"},
	problem.Internal:             {500, "Something went wrong"},
	problem.PaymentsMoved:        {503, "Payments does not work here right now"},
	problem.PaymentsUnavailable:  {503, "Payment is not available right now"},
	problem.ServiceUnavailable:   {503, "Service unavailable"},
}

// writeError answers with application/problem+json. The cause of a fault goes to the log only.
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var p *problem.Error
	switch {
	case errors.As(err, &p):
	case errors.Is(r.Context().Err(), context.Canceled):
		p = problem.New(problem.ServiceUnavailable) // the client is gone, nobody reads this
	case errors.Is(err, errNotReady):
		s.Log.ErrorContext(r.Context(), "not ready", logging.Error(err))
		p = &problem.Error{Code: problem.ServiceUnavailable, RetryAfter: 5 * time.Second}
	case database.Unavailable(err):
		s.Log.ErrorContext(r.Context(), "database unavailable", logging.Error(err))
		p = &problem.Error{Code: problem.ServiceUnavailable, RetryAfter: 5 * time.Second}
	default:
		s.Log.ErrorContext(r.Context(), "unhandled error", logging.Error(err))
		p = problem.New(problem.Internal)
	}
	writeProblem(w, r, p)
}

func writeProblem(w http.ResponseWriter, r *http.Request, p *problem.Error) {
	answer := answers[p.Code]
	fields := p.Fields
	if fields == nil {
		fields = []problem.Field{} // an empty list, not null
	}
	body, _ := json.Marshal(struct {
		Type      string          `json:"type"`
		Title     string          `json:"title"`
		Status    int             `json:"status"`
		Code      problem.Code    `json:"code"`
		Detail    string          `json:"detail,omitempty"`
		RequestID string          `json:"request_id"`
		Errors    []problem.Field `json:"errors"`
	}{"about:blank", answer.title, answer.status, p.Code, p.Detail, logging.RequestID(r.Context()), fields})

	w.Header().Set("Content-Type", "application/problem+json")
	if p.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(p.RetryAfter.Seconds()))))
	}
	w.WriteHeader(answer.status)
	_, _ = w.Write(body) // it fails only when the client is gone
}

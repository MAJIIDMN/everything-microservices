package api

import (
	"net/http"
	"regexp"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

func (a *API) cart(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	cart, err := a.Service.Cart(r.Context(), caller.UserID)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, cart)
}

func (a *API) addToCart(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	courseID, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	cart, err := a.Service.AddToCart(r.Context(), caller.UserID, courseID)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, cart)
}

func (a *API) removeFromCart(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	courseID, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	cart, err := a.Service.RemoveFromCart(r.Context(), caller.UserID, courseID)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, cart)
}

func (a *API) orders(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	q, err := readQuery(r)
	if err != nil {
		return err
	}
	page := q.page()
	if err := q.check(); err != nil {
		return err
	}
	orders, err := a.Service.Orders(r.Context(), caller.UserID, page)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, orders)
}

func (a *API) createOrder(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	in, err := readBody(w, r, smallBody)
	if err != nil {
		return err
	}
	expected := in.money("expected_total")
	if err := in.check(); err != nil {
		return err
	}
	order, err := a.Service.CreateOrder(r.Context(), caller.UserID, key, expected)
	if err != nil {
		return err
	}
	return reply(w, http.StatusCreated, order)
}

func (a *API) order(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := pathID(r, "order_id")
	if err != nil {
		return err
	}
	order, err := a.Service.Order(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, order)
}

func (a *API) pay(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := pathID(r, "order_id")
	if err != nil {
		return err
	}
	in, err := readBody(w, r, smallBody)
	if err != nil {
		return err
	}
	token := in.secret("payment_token", 0, noLimit)
	if err := in.check(); err != nil {
		return err
	}
	order, err := a.Service.Pay(r.Context(), caller.UserID, id, token)
	if err != nil {
		return err
	}
	return reply(w, http.StatusAccepted, order)
}

func (a *API) cancelOrder(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := pathID(r, "order_id")
	if err != nil {
		return err
	}
	order, err := a.Service.CancelOrder(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, order)
}

func (a *API) refundOrder(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := pathID(r, "order_id")
	if err != nil {
		return err
	}
	in, err := readBody(w, r, smallBody)
	if err != nil {
		return err
	}
	reason := in.text("reason", 1, 500)
	if err := in.check(); err != nil {
		return err
	}
	order, err := a.Service.RefundOrder(r.Context(), caller.UserID, id, reason)
	if err != nil {
		return err
	}
	return reply(w, http.StatusAccepted, order)
}

func idempotencyKey(r *http.Request) (uuid.UUID, error) {
	const name = "Idempotency-Key"
	text, err := requiredHeader(r, name)
	if err != nil {
		return uuid.UUID{}, err
	}
	key, err := uuid.Parse(text)
	if err != nil {
		return uuid.UUID{}, invalid(name, "invalid_format")
	}
	return key, nil
}

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// money takes an amount.
func (in *input) money(name string) service.Money {
	value, ok := in.take(name)
	if !ok {
		return service.Money{}
	}
	object, ok := in.object(name, value)
	if !ok {
		return service.Money{}
	}
	money := service.Money{AmountMinor: object.integer("amount_minor", 0, noLimit)}
	if text, ok := object.string("currency", 0, noLimit); ok {
		if !currencyCode.MatchString(text) {
			object.mistake("currency", "invalid_format")
		}
		money.Currency = text
	}
	object.ignoreOthers()
	return money
}

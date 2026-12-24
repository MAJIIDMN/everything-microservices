// Package api is the HTTP side of ordering: carts, orders, paying and refunds.
package api

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/domain"
)

type api struct {
	service *domain.Service
}

// Routes lists what this module answers.
func Routes(service *domain.Service, callers httpapi.Callers) httpapi.Routes {
	a := &api{service: service}
	return httpapi.Routes{
		"GET /v1/cart":                       callers.SignedIn(a.cart),
		"PUT /v1/cart/items/{course_id}":     callers.SignedIn(a.addToCart),
		"DELETE /v1/cart/items/{course_id}":  callers.SignedIn(a.removeFromCart),
		"GET /v1/orders":                     callers.SignedIn(a.orders),
		"POST /v1/orders":                    callers.SignedIn(a.createOrder),
		"GET /v1/orders/{order_id}":          callers.SignedIn(a.order),
		"POST /v1/orders/{order_id}/payment": callers.SignedIn(a.pay),
		"POST /v1/orders/{order_id}/cancel":  callers.SignedIn(a.cancelOrder),
		"POST /v1/orders/{order_id}/refund":  callers.SignedIn(a.refundOrder),
	}
}

func (a *api) cart(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	cart, err := a.service.Cart(r.Context(), caller.UserID)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, cart)
}

func (a *api) addToCart(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	courseID, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	cart, err := a.service.AddToCart(r.Context(), caller.UserID, courseID)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, cart)
}

func (a *api) removeFromCart(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	courseID, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	cart, err := a.service.RemoveFromCart(r.Context(), caller.UserID, courseID)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, cart)
}

func (a *api) orders(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	q, err := httpapi.ReadQuery(r)
	if err != nil {
		return err
	}
	query := q.Page()
	if err := q.Check(); err != nil {
		return err
	}
	orders, err := a.service.Orders(r.Context(), caller.UserID, query)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, orders)
}

func (a *api) createOrder(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	in, err := httpapi.ReadBody(w, r, httpapi.SmallBody)
	if err != nil {
		return err
	}
	expected := in.Money("expected_total")
	if err := in.Check(); err != nil {
		return err
	}
	order, err := a.service.CreateOrder(r.Context(), caller.UserID, key, expected)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusCreated, order)
}

func (a *api) order(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := httpapi.PathID(r, "order_id")
	if err != nil {
		return err
	}
	order, err := a.service.Order(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, order)
}

func (a *api) pay(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := httpapi.PathID(r, "order_id")
	if err != nil {
		return err
	}
	in, err := httpapi.ReadBody(w, r, httpapi.SmallBody)
	if err != nil {
		return err
	}
	token := in.Secret("payment_token", 0, httpapi.NoLimit)
	if err := in.Check(); err != nil {
		return err
	}
	order, err := a.service.Pay(r.Context(), caller.UserID, id, token)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusAccepted, order)
}

func (a *api) cancelOrder(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := httpapi.PathID(r, "order_id")
	if err != nil {
		return err
	}
	order, err := a.service.CancelOrder(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, order)
}

func (a *api) refundOrder(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := httpapi.PathID(r, "order_id")
	if err != nil {
		return err
	}
	in, err := httpapi.ReadBody(w, r, httpapi.SmallBody)
	if err != nil {
		return err
	}
	reason := in.Text("reason", 1, 500)
	if err := in.Check(); err != nil {
		return err
	}
	order, err := a.service.RefundOrder(r.Context(), caller.UserID, id, reason)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusAccepted, order)
}

func idempotencyKey(r *http.Request) (uuid.UUID, error) {
	const name = "Idempotency-Key"
	text, err := httpapi.RequiredHeader(r, name)
	if err != nil {
		return uuid.UUID{}, err
	}
	key, err := httpapi.ParseID(text)
	if err != nil {
		return uuid.UUID{}, httpapi.Invalid(name, "invalid_format")
	}
	return key, nil
}

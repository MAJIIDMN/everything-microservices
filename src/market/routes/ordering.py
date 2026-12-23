from typing import Annotated
from uuid import UUID

from fastapi import APIRouter, Header

from market.db import Db
from market.openapi import responses
from market.routes.auth import SignedInUser
from market.routes.parameters import Cursor, Limit, Provider, SettingsOf
from market.schemas import Cart, CreateOrderRequest, Order, Page, PayRequest, RefundRequest
from market.services import cart, orders, payments

router = APIRouter(prefix="/v1", tags=["ordering"])


@router.get(
    "/cart",
    operation_id="getCart",
    summary="The cart with current prices",
    responses=responses(200, 401),
)
def get_cart(caller: SignedInUser, db: Db) -> Cart:
    return cart.get(db, caller.user_id)


@router.put(
    "/cart/items/{course_id}",
    operation_id="addToCart",
    summary="Put a course in the cart. Repeating it changes nothing",
    responses=responses(200, 401, 404, 409, 422),
)
def add_to_cart(course_id: UUID, caller: SignedInUser, db: Db) -> Cart:
    return cart.add(db, caller.user_id, course_id)


@router.delete(
    "/cart/items/{course_id}",
    operation_id="removeFromCart",
    summary="Take a course out of the cart",
    responses=responses(200, 401, 422),
)
def remove_from_cart(course_id: UUID, caller: SignedInUser, db: Db) -> Cart:
    return cart.remove(db, caller.user_id, course_id)


@router.get(
    "/orders",
    operation_id="listOrders",
    summary="Own orders, newest first",
    responses=responses(200, 401, 422),
)
def list_orders(
    caller: SignedInUser, db: Db, cursor: Cursor = None, limit: Limit = 20
) -> Page[Order]:
    return orders.list_own(db, caller.user_id, cursor, limit)


@router.post(
    "/orders",
    operation_id="createOrder",
    summary="Turn the cart into an order",
    description="Repeating a call with the same key and body returns the first order. "
    "The cart is emptied.",
    status_code=201,
    responses=responses(201, 401, 409, 422),
)
def create_order(
    body: CreateOrderRequest,
    caller: SignedInUser,
    db: Db,
    settings: SettingsOf,
    idempotency_key: Annotated[
        UUID,
        Header(
            alias="Idempotency-Key",
            description="New UUID per attempt to buy. Reuse it when retrying.",
        ),
    ],
) -> Order:
    return orders.create(db, caller.user_id, idempotency_key, body, settings.time_to_pay)


@router.get(
    "/orders/{order_id}",
    operation_id="getOrder",
    summary="One order. Poll this after a payment",
    responses=responses(200, 401, 404, 422),
)
def get_order(order_id: UUID, caller: SignedInUser, db: Db) -> Order:
    return orders.get_own(db, caller.user_id, order_id)


@router.post(
    "/orders/{order_id}/payment",
    operation_id="payOrder",
    summary="Start paying. The result arrives on the order",
    status_code=202,
    responses=responses(202, 401, 404, 409, 422, 503),
)
def pay_order(
    order_id: UUID,
    body: PayRequest,
    caller: SignedInUser,
    db: Db,
    provider: Provider,
    settings: SettingsOf,
) -> Order:
    token, check_after = body.payment_token, settings.check_payments_after
    return payments.start(db, provider, caller.user_id, order_id, token, check_after)


@router.post(
    "/orders/{order_id}/cancel",
    operation_id="cancelOrder",
    summary="Cancel an unpaid order",
    responses=responses(200, 401, 404, 409, 422),
)
def cancel_order(order_id: UUID, caller: SignedInUser, db: Db) -> Order:
    return orders.cancel(db, caller.user_id, order_id)


@router.post(
    "/orders/{order_id}/refund",
    operation_id="refundOrder",
    summary="Ask for a refund within 14 days",
    status_code=202,
    responses=responses(202, 401, 404, 409, 422),
)
def refund_order(order_id: UUID, body: RefundRequest, caller: SignedInUser, db: Db) -> Order:
    return payments.refund(db, caller.user_id, order_id, body.reason)

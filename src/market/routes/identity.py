from fastapi import APIRouter, Request, Response

from market.db import Db
from market.openapi import responses
from market.routes.auth import RefreshCookie, SignedInUser, client_address
from market.schemas import LoginRequest, RegisterRequest, Session, User
from market.security import ACCESS_TOKEN_LIFE, Identity, issue_access_token
from market.services import accounts

router = APIRouter(prefix="/v1", tags=["identity"])

COOKIE_PATH = "/v1/auth"
SETS_COOKIE = {"headers": {"Set-Cookie": {"schema": {"type": "string"}}}}


def _session(request: Request, response: Response, signed_in: accounts.SignedIn) -> Session:
    user = signed_in.user
    secret = request.app.state.settings.token_secret.get_secret_value()
    response.set_cookie(
        "refresh_token",
        signed_in.refresh_token,
        max_age=int(accounts.REFRESH_TOKEN_LIFE.total_seconds()),
        path=COOKIE_PATH,
        secure=True,
        httponly=True,
        samesite="strict",
    )
    return Session(
        access_token=issue_access_token(Identity(user.id, user.role), secret),
        expires_in=int(ACCESS_TOKEN_LIFE.total_seconds()),
        user=User.model_validate(user),
    )


@router.post(
    "/auth/register",
    operation_id="register",
    summary="Create an account and sign in",
    status_code=201,
    responses=responses(201, 409, 422, 429, **SETS_COOKIE),
)
def register(body: RegisterRequest, request: Request, response: Response, db: Db) -> Session:
    signed_in = accounts.register(
        db,
        email=body.email,
        password=body.password,
        display_name=body.display_name,
        role=body.role,
        address=client_address(request),
        limit=request.app.state.settings.registrations_per_address,
    )
    return _session(request, response, signed_in)


@router.post(
    "/auth/login",
    operation_id="login",
    summary="Sign in",
    responses=responses(200, 401, 422, 429, **SETS_COOKIE),
)
def login(body: LoginRequest, request: Request, response: Response, db: Db) -> Session:
    signed_in = accounts.login(
        db, email=body.email, password=body.password, address=client_address(request)
    )
    return _session(request, response, signed_in)


@router.post(
    "/auth/refresh",
    operation_id="refresh",
    summary="Swap the refresh cookie for a new session",
    responses=responses(200, 401, **SETS_COOKIE),
)
def refresh(token: RefreshCookie, request: Request, response: Response, db: Db) -> Session:
    return _session(request, response, accounts.refresh(db, token))


@router.post(
    "/auth/logout",
    operation_id="logout",
    summary="End the session and revoke its tokens",
    status_code=204,
    responses=responses(204),
)
def logout(token: RefreshCookie, response: Response, db: Db) -> None:
    accounts.logout(db, token)
    response.delete_cookie(
        "refresh_token", path=COOKIE_PATH, secure=True, httponly=True, samesite="strict"
    )


@router.get(
    "/me", operation_id="getMe", summary="The signed-in user", responses=responses(200, 401)
)
def get_me(caller: SignedInUser, db: Db) -> User:
    return User.model_validate(accounts.get_user(db, caller.user_id))

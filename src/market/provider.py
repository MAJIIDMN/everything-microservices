"""Client of the payment provider."""

from typing import Literal

import httpx2
from pydantic import BaseModel, ValidationError


class Charge(BaseModel):
    id: str
    status: Literal["processing", "captured", "failed", "refunded"]
    failure_code: str | None = None


class UnknownToken(Exception):
    """The provider refused the token, there is no charge."""


class NotReached(Exception):
    """The request never arrived, there is no charge."""


class NoAnswer(Exception):
    """The request may have arrived. Only the provider knows if there is a charge."""


class ProviderClient:
    def __init__(self, http: httpx2.Client) -> None:
        self._http = http

    @classmethod
    def for_url(cls, url: str) -> "ProviderClient":
        return cls(httpx2.Client(base_url=url, timeout=httpx2.Timeout(5, connect=2)))

    def close(self) -> None:
        self._http.close()

    def create_charge(self, reference: str, amount_minor: int, currency: str, token: str) -> Charge:
        """The provider creates one charge per reference, also when this is repeated."""
        body = {
            "reference": reference,
            "amount_minor": amount_minor,
            "currency": currency,
            "token": token,
        }
        response = self._request("POST", "/charges", json=body)
        if response.status_code == 422:
            raise UnknownToken
        return self._charge(response)

    def find_charge(self, reference: str) -> Charge | None:
        response = self._request("GET", "/charges", params={"reference": reference})
        return None if response.status_code == 404 else self._charge(response)

    def refund(self, charge_id: str) -> Charge:
        """Repeating it does not pay back twice."""
        return self._charge(self._request("POST", f"/charges/{charge_id}/refund"))

    def _request(
        self,
        method: str,
        path: str,
        *,
        json: dict[str, object] | None = None,
        params: dict[str, str] | None = None,
    ) -> httpx2.Response:
        try:
            return self._http.request(method, path, json=json, params=params)
        except (httpx2.ConnectError, httpx2.ConnectTimeout, httpx2.PoolTimeout) as error:
            raise NotReached from error
        except httpx2.TransportError as error:
            raise NoAnswer from error

    @staticmethod
    def _charge(response: httpx2.Response) -> Charge:
        if not response.is_success:
            raise NoAnswer(f"status {response.status_code}")
        try:
            return Charge.model_validate_json(response.content)
        except ValidationError as error:
            raise NoAnswer("unreadable answer") from error
